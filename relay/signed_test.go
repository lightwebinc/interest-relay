package relay

import (
	"context"
	"net/netip"
	"path/filepath"
	"testing"
	"time"

	"github.com/lightwebinc/bcommon/interestsig"
	"github.com/lightwebinc/shard-common/interest"

	"github.com/lightwebinc/interest-relay/admit"
)

func keyFile(t *testing.T, name string) (func([]byte) ([]byte, error), interestsig.KeySet) {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if _, err := admit.Keygen(p); err != nil {
		t.Fatal(err)
	}
	sign, pub, err := admit.LoadSigner(p)
	if err != nil {
		t.Fatal(err)
	}
	ks, err := interestsig.ParseKeys(pub)
	if err != nil {
		t.Fatal(err)
	}
	return sign, ks
}

// Signed mode end to end: a host signs to the relay with a key the relay
// lists, the relay signs upward with its own key, which the terminus lists.
// A host that does not sign, or signs with another key, gets nothing held.
func TestSignedChain(t *testing.T) {
	hostSign, hostKeys := keyFile(t, "host")
	relaySign, relayKeys := keyFile(t, "relay")
	strangerSign, _ := keyFile(t, "stranger")

	// The terminus admits only the relay's key.
	conn, taddr := listen(t, "127.0.0.1")
	termAuth, _ := admit.NewKeys(relayKeys)
	trcv := interest.NewReceiver(interest.ReceiverConfig{Policy: &openPolicy{}, Authorizer: termAuth, Lifetimes: shortLives})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = interest.ServeReceiver(ctx, conn, trcv, interest.ServeOptions{Tick: 50 * time.Millisecond})
	}()
	t.Cleanup(func() { cancel(); <-done })

	relayAuth, _ := admit.NewKeys(hostKeys)
	r := startRelay(t, "127.0.0.2", Config{Upstreams: []netip.AddrPort{taddr}, Authorizer: relayAuth, Sign: relaySign})

	start := func(ip string, sign func([]byte) ([]byte, error)) *interest.Client {
		hc, _ := listen(t, ip)
		c := interest.NewClient(interest.ClientConfig{SenderID: interest.NewSenderID("host-" + ip), Upstreams: []netip.AddrPort{r.addr}, Sign: sign})
		hctx, hcancel := context.WithCancel(context.Background())
		hd := make(chan struct{})
		go func() { defer close(hd); _ = interest.RunClient(hctx, hc, c, interest.RunOptions{}) }()
		t.Cleanup(func() { hcancel(); <-hd })
		return c
	}
	good := start("127.0.0.4", hostSign)
	unsigned := start("127.0.0.5", nil)
	stranger := start("127.0.0.6", strangerSign)
	for _, x := range topics("good", 20) {
		good.Add(x)
	}
	unsigned.Add(topic("unsigned"))
	stranger.Add(topic("stranger"))

	eventually(t, 10*time.Second, "the signed host's topics at the terminus", func() bool {
		return len(trcv.Live("edge")) == 20
	})
	time.Sleep(300 * time.Millisecond)
	if trcv.IsLive("edge", topic("unsigned")) || trcv.IsLive("edge", topic("stranger")) {
		t.Fatal("an unlisted sender's topic reached the terminus")
	}
	if got := r.r.Receiver().Stats().BadSignatures; got == 0 {
		t.Fatal("the relay counted no refused signatures")
	}
	if s := trcv.Senders(); len(s) != 1 {
		t.Fatalf("terminus senders %+v", s)
	}
	if st := unsigned.Upstreams()[0].Stats.Signature; st == 0 {
		t.Fatal("the unsigned host was not told")
	}
}
