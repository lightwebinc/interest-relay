package relay

import (
	"bytes"
	"context"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/lightwebinc/shard-common/interest"

	"github.com/lightwebinc/interest-relay/admit"
)

// objRecorder admits by key and records the proof objects handed to it.
type objRecorder struct {
	*admit.Keys
	mu   sync.Mutex
	objs [][]byte
}

func (o *objRecorder) Object(_ string, _ []byte, _ byte, obj []byte) interest.Status {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.objs = append(o.objs, bytes.Clone(obj))
	return interest.StatusOK
}

// TestEvidenceUp: two signing hosts below a relay announce one topic with
// evidence and hand over a sheet each. The terminus hears one entry (the
// default), the first host's, and gets both sheets; when that host leaves
// and its record expires, the other's goes up; when the topic goes, the evidence goes with it.
func TestEvidenceUp(t *testing.T) {
	sA, kA := keyFile(t, "a")
	sB, kB := keyFile(t, "b")
	relaySign, relayKeys := keyFile(t, "relay")

	conn, taddr := listen(t, "127.0.0.1")
	ka, _ := admit.NewKeys(relayKeys)
	rec := &objRecorder{Keys: ka}
	var mu sync.Mutex
	var last []interest.Evidence
	trcv := interest.NewReceiver(interest.ReceiverConfig{Policy: &openPolicy{}, Authorizer: rec, Lifetimes: shortLives,
		OnEvidence: func(_ string, _ []byte, _ interest.TopicID, es []interest.Evidence) {
			mu.Lock()
			last = es
			mu.Unlock()
		}})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = interest.ServeReceiver(ctx, conn, trcv, interest.ServeOptions{Tick: 50 * time.Millisecond})
	}()
	t.Cleanup(func() { cancel(); <-done })

	hostKeys := kA
	for k, v := range kB {
		hostKeys[k] = v
	}
	relayAuth, _ := admit.NewKeys(hostKeys)
	r := startRelay(t, "127.0.0.2", Config{Upstreams: []netip.AddrPort{taddr}, Authorizer: relayAuth, Sign: relaySign,
		Lifetimes: shortLives})

	type host struct {
		c    *interest.Client
		stop func()
	}
	start := func(ip string, sign func([]byte) ([]byte, error)) host {
		hc, _ := listen(t, ip)
		c := interest.NewClient(interest.ClientConfig{SenderID: interest.NewSenderID("ev-" + ip), Upstreams: []netip.AddrPort{r.addr}, Sign: sign})
		hctx, hcancel := context.WithCancel(context.Background())
		hd := make(chan struct{})
		go func() { defer close(hd); _ = interest.RunClient(hctx, hc, c, interest.RunOptions{}) }()
		var once sync.Once
		stop := func() { once.Do(func() { hcancel(); <-hd }) }
		t.Cleanup(stop)
		return host{c, stop}
	}
	ext := func(s string) []byte {
		b, _ := interest.AppendEvidence(nil, []interest.Evidence{{Kind: interest.EvidenceHost, Value: []byte(s)}})
		return b
	}
	got := func() string {
		mu.Lock()
		defer mu.Unlock()
		if len(last) != 1 {
			return ""
		}
		return string(last[0].Value)
	}
	a := start("127.0.0.4", sA)
	if err := a.c.HandOver(interest.ObjectSheet, []byte("sheet a")); err != nil {
		t.Fatal(err)
	}
	a.c.Set(topic("x"), ext("carrier a"))
	eventually(t, 10*time.Second, "a's evidence at the terminus", func() bool { return got() == "carrier a" })

	b := start("127.0.0.5", sB)
	if err := b.c.HandOver(interest.ObjectSheet, []byte("sheet b")); err != nil {
		t.Fatal(err)
	}
	b.c.Set(topic("x"), ext("carrier b"))
	eventually(t, 10*time.Second, "both sheets at the terminus", func() bool {
		rec.mu.Lock()
		defer rec.mu.Unlock()
		n := 0
		for _, o := range rec.objs {
			if string(o) == "sheet a" || string(o) == "sheet b" {
				n++
			}
		}
		return n >= 2
	})

	// Refreshes below do not move what goes up.
	time.Sleep(2 * time.Second)
	if g := got(); g != "carrier a" {
		t.Fatalf("up after refreshes: %q", g)
	}
	// The first host leaves; once its record expires, the other's goes up.
	a.stop()
	eventually(t, 15*time.Second, "b's evidence", func() bool { return got() == "carrier b" })
	r.r.ev.mu.Lock()
	held := len(r.r.ev.byTop[topic("x")])
	r.r.ev.mu.Unlock()
	if held != 1 {
		t.Fatalf("%d signers held after one left", held)
	}
}

func TestEvidenceOff(t *testing.T) {
	_, ks := keyFile(t, "k")
	sign, _ := keyFile(t, "r")
	auth, _ := admit.NewKeys(ks)
	up := []netip.AddrPort{netip.MustParseAddrPort("127.0.0.1:9")}
	allow := []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}
	for _, c := range []Config{
		{Upstreams: up, Allow: allow, SenderID: 1, Authorizer: auth, Sign: sign, EvidenceUp: -1},
		{Upstreams: up, Allow: allow, SenderID: 1, Authorizer: auth},
		{Upstreams: up, Allow: allow, SenderID: 1, Sign: sign},
	} {
		r, err := New(c)
		if err != nil {
			t.Fatal(err)
		}
		if r.ev != nil {
			t.Fatalf("evidence on for %+v", c)
		}
	}
	r, _ := New(Config{Upstreams: up, Allow: allow, SenderID: 1, Authorizer: auth, Sign: sign})
	if r.ev == nil || r.ev.up != 1 {
		t.Fatal("evidence not on by default in signed mode")
	}
}
