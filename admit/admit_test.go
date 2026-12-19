package admit

import (
	"encoding/hex"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lightwebinc/bcommon/interestsig"
	"github.com/lightwebinc/shard-common/interest"
)

func TestKeygenSignVerify(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "k")
	pub, err := Keygen(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Keygen(p); err == nil {
		t.Fatal("overwrote an existing key")
	}
	sign, pub2, err := LoadSigner(p)
	if err != nil || pub2 != pub {
		t.Fatalf("load: %v %s %s", err, pub, pub2)
	}
	ks, _ := interestsig.ParseKeys(pub)
	k, err := NewKeys(ks)
	if err != nil {
		t.Fatal(err)
	}
	msg := []byte("datagram")
	sig, _ := sign(msg)
	src := netip.MustParseAddrPort("[2001:db8::1]:1")
	if key, ok := k.Verify("p", src, msg, sig); !ok || hex.EncodeToString(key) != pub {
		t.Fatal("listed key refused")
	}
	if _, ok := k.Verify("p", src, msg, nil); ok {
		t.Fatal("unsigned accepted")
	}
	other := filepath.Join(dir, "o")
	_, _ = Keygen(other)
	osign, _, _ := LoadSigner(other)
	osig, _ := osign(msg)
	if _, ok := k.Verify("p", src, msg, osig); ok {
		t.Fatal("unlisted key accepted")
	}
	if err := os.Chmod(p, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadSigner(p); err == nil {
		t.Fatal("a key readable by others was loaded")
	}
	for i, bad := range []string{strings.Repeat("00", 32), strings.Repeat("ff", 32)} {
		q := filepath.Join(dir, "bad"+string(rune('0'+i)))
		if err := os.WriteFile(q, []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := LoadSigner(q); err == nil {
			t.Fatalf("key %s.. outside [1, N-1] loaded", bad[:8])
		}
	}
	if _, err := NewKeys(interestsig.KeySet{}); err == nil {
		t.Fatal("empty list accepted")
	}
}

// TestKeysSellNothing: past a quota, a listed key buys nothing; the sender
// hears the quota's own refusal (shard-common maps StatusUnsupported).
func TestKeysSellNothing(t *testing.T) {
	pub, err := Keygen(filepath.Join(t.TempDir(), "k"))
	if err != nil {
		t.Fatal(err)
	}
	ks, _ := interestsig.ParseKeys(pub)
	k, err := NewKeys(ks)
	if err != nil {
		t.Fatal(err)
	}
	if got := k.Admit("p", nil, interest.TopicID{}, []byte{1, 2}); got != interest.StatusUnsupported {
		t.Fatalf("Admit: %v", got)
	}
}
