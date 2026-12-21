// Package admit is the relay's credential check for topic interest: signed
// mode, in which a sender below must sign every message with a key the
// relay lists, and the relay's own key, with which it signs upward. A relay
// never forwards a credential; it presents its own. Host evidence, which a
// relay may pass upward, is not a credential: the relay does not act on it.
//
// Signatures are BRC-77, made to anyone ([interestsig]): the relay checks
// them with public keys alone.
package admit

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/netip"
	"os"
	"strings"

	ec "github.com/bsv-blockchain/go-sdk/primitives/ec"
	"github.com/lightwebinc/bcommon/interestsig"
	"github.com/lightwebinc/shard-common/interest"
)

// Keys admits senders that sign with a listed key. It implements
// [interest.Authorizer]. It sells no topics past a quota: the relay's own
// caps and its policy's quota bound what a listed sender may ask for.
type Keys struct {
	keys interestsig.KeySet
}

// NewKeys returns an authorizer for a non-empty key list.
func NewKeys(keys interestsig.KeySet) (*Keys, error) {
	if len(keys) == 0 {
		return nil, errors.New("admit: an empty key list would refuse every sender")
	}
	return &Keys{keys: keys}, nil
}

// Verify refuses an unsigned message, a bad signature and an unlisted key.
func (k *Keys) Verify(_ string, _ netip.AddrPort, signed, sig []byte) ([]byte, bool) {
	if sig == nil {
		return nil, false
	}
	key, err := k.keys.Verify(signed, sig) // the list first: an unlisted key costs no verification
	if err != nil {
		return nil, false
	}
	return key, true
}

// Admit sells nothing past the quota: the sender hears the quota's own
// refusal.
func (*Keys) Admit(string, []byte, interest.TopicID, []byte) interest.Status {
	return interest.StatusUnsupported
}

// Object refuses proof objects: signed mode takes none. A relay passing
// host evidence upward keeps sheets past this refusal.
func (*Keys) Object(string, []byte, byte, []byte) interest.Status { return interest.StatusUnsupported }

// Terms offers nothing beyond the signature.
func (*Keys) Terms(string) []byte { return nil }

// LoadSigner reads an interest key file (64 hex characters, the private
// key) and returns the signer for the interest client and the public key in
// hex, to put on the upstream's list.
func LoadSigner(path string) (func([]byte) ([]byte, error), string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = f.Close() }()
	// The mode is checked on the file opened, before the secret is read.
	fi, err := f.Stat()
	if err != nil {
		return nil, "", err
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return nil, "", fmt.Errorf("admit: %s is readable by others (mode %v); chmod 600 it", path, fi.Mode().Perm())
	}
	b, err := io.ReadAll(io.LimitReader(f, 4096))
	if err != nil {
		return nil, "", err
	}
	raw, err := hex.DecodeString(strings.TrimSpace(string(b)))
	// A private key is a scalar in [1, N-1]: zero, or N and above, would load
	// and sign, under a public key no one can usefully register.
	if k := new(big.Int).SetBytes(raw); err == nil && (k.Sign() == 0 || k.Cmp(ec.S256().N) >= 0) {
		err = errors.New("not a valid secp256k1 private key")
	}
	if err != nil || len(raw) != 32 {
		return nil, "", fmt.Errorf("admit: %s does not hold a 32-byte private key in hex", path)
	}
	priv, pub := ec.PrivateKeyFromBytes(raw)
	return interestsig.Signer(priv), hex.EncodeToString(pub.Compressed()), nil
}

// Keygen writes a new interest key to path, which must not exist, readable
// by its owner only, and returns its public key in hex.
func Keygen(path string) (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	priv, pub := ec.PrivateKeyFromBytes(raw)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	_, err = fmt.Fprintln(f, hex.EncodeToString(priv.Serialize()))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		// Leave no partial file behind: a retry would refuse it as existing.
		_ = os.Remove(path)
		return "", err
	}
	return hex.EncodeToString(pub.Compressed()), nil
}
