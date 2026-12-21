package relay

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"sync"
	"time"

	"github.com/lightwebinc/shard-common/interest"
)

// DefaultMaxKept bounds the proof objects a relay keeps for the hosts below.
const DefaultMaxKept = 64

// evidence is the host evidence the relay passes upward: per topic, the
// latest entries each signer below sent, and the proof objects (sheets)
// those hosts handed over, kept so the hop above can check the evidence.
// The relay checks nothing: each hop decides under its own policy.
type evidence struct {
	r       *Relay
	up      int // entries per record upward
	maxKept int

	mu    sync.Mutex
	live  map[interest.TopicID]bool
	byTop map[interest.TopicID]map[string]heard // by signer key (hex)
	sent  map[interest.TopicID][]byte           // the extension last sent
	kept  map[[32]byte]time.Time                // object hash -> last handed over
}

type heard struct {
	es    []interest.Evidence
	first time.Time // first heard with these entries
	key   string
}

func newEvidence(r *Relay, up, maxKept int) *evidence {
	if maxKept <= 0 {
		maxKept = DefaultMaxKept
	}
	return &evidence{r: r, up: up, maxKept: maxKept,
		live: make(map[interest.TopicID]bool), byTop: make(map[interest.TopicID]map[string]heard),
		sent: make(map[interest.TopicID][]byte), kept: make(map[[32]byte]time.Time)}
}

// change records the union's change and returns the extension to announce.
func (e *evidence) change(t interest.TopicID, live bool) []byte {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !live {
		delete(e.live, t)
		delete(e.byTop, t)
		delete(e.sent, t)
		return nil
	}
	e.live[t] = true
	ext := e.extLocked(t)
	e.sent[t] = ext
	return ext
}

// heard stores what a signer below sent for a topic, or forgets it (nil
// entries: the signer's evidence is gone), and announces the topic upward
// again when its extension changes.
func (e *evidence) heard(key []byte, t interest.TopicID, es []interest.Evidence) {
	now := time.Now()
	k := hex.EncodeToString(key)
	e.mu.Lock()
	m := e.byTop[t]
	if m == nil {
		m = make(map[string]heard)
		e.byTop[t] = m
	}
	first := now
	if old, ok := m[k]; ok && sameEvidence(old.es, es) {
		first = old.first
	}
	if es == nil {
		delete(m, k)
	} else {
		m[k] = heard{es: es, first: first, key: k}
	}
	var ext []byte
	changed := false
	if e.live[t] {
		ext = e.extLocked(t)
		if !bytes.Equal(ext, e.sent[t]) {
			e.sent[t] = ext
			changed = true
		}
	}
	e.mu.Unlock()
	if changed {
		e.r.cli.Set(t, ext)
	}
}

// extLocked is the relay's own extension plus up to e.up distinct entries,
// longest held first, so refreshes below do not change what goes up.
func (e *evidence) extLocked(t interest.TopicID) []byte {
	ext := bytes.Clone(e.r.advertise)
	m := e.byTop[t]
	hs := make([]heard, 0, len(m))
	for _, h := range m {
		hs = append(hs, h)
	}
	sort.Slice(hs, func(i, j int) bool {
		if !hs[i].first.Equal(hs[j].first) {
			return hs[i].first.Before(hs[j].first)
		}
		return hs[i].key < hs[j].key
	})
	var out []interest.Evidence
	seen := make(map[string]bool)
	for _, h := range hs {
		for _, x := range h.es {
			if len(out) == e.up {
				break
			}
			id := string(append([]byte{x.Kind}, x.Value...))
			if !seen[id] {
				seen[id] = true
				out = append(out, x)
			}
		}
	}
	if len(out) > 0 {
		if v, err := interest.AppendEvidence(nil, out); err == nil {
			ext = append(ext, v...)
		}
	}
	return ext
}

// object keeps a sheet handed over from below, to hand it upward. The
// oldest is let go past the bound.
func (e *evidence) object(kind byte, obj []byte) interest.Status {
	if kind != interest.ObjectSheet {
		return interest.StatusUnsupported
	}
	h := sha256.Sum256(obj)
	e.mu.Lock()
	_, had := e.kept[h]
	e.kept[h] = time.Now()
	var drop [][32]byte
	for len(e.kept) > e.maxKept {
		var old [32]byte
		var at time.Time
		first := true
		for k, t := range e.kept {
			if first || t.Before(at) {
				old, at, first = k, t, false
			}
		}
		delete(e.kept, old)
		drop = append(drop, old)
	}
	e.mu.Unlock()
	for _, d := range drop {
		e.r.cli.Drop(d)
	}
	if !had {
		if err := e.r.cli.Keep(kind, obj); err != nil {
			return interest.StatusUnsupported
		}
	}
	return interest.StatusOK
}

// passAuth is the configured authorizer, with proof objects from below
// kept for the hop above instead of refused.
type passAuth struct {
	interest.Authorizer
	e *evidence
}

func (a passAuth) Object(p string, key []byte, kind byte, obj []byte) interest.Status {
	if st := a.Authorizer.Object(p, key, kind, obj); st.Served() {
		return st
	}
	return a.e.object(kind, obj)
}

func sameEvidence(a, b []interest.Evidence) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Kind != b[i].Kind || !bytes.Equal(a[i].Value, b[i].Value) {
			return false
		}
	}
	return true
}
