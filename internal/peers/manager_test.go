package peers

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/Vermont-Secure-Computing/decentralized-clock/internal/chain"
	"github.com/Vermont-Secure-Computing/decentralized-clock/internal/state"
)

// fakeDialer: every session handshakes, gossips a list once, and lasts
// until cancelled, unless the address is in fail.
type fakeDialer struct {
	mu     sync.Mutex
	gossip []string
	fail   map[string]bool
	open   map[string]bool
}

func (f *fakeDialer) Addr(p string) string { return p }

func (f *fakeDialer) Session(ctx context.Context, addr string, out chan<- chain.Announcement, learn func([]string), connected func()) error {
	f.mu.Lock()
	if f.fail[addr] {
		f.mu.Unlock()
		return errors.New("refused")
	}
	f.open[addr] = true
	g := f.gossip
	f.mu.Unlock()
	connected()
	learn(g)
	<-ctx.Done()
	f.mu.Lock()
	delete(f.open, addr)
	f.mu.Unlock()
	return ctx.Err()
}

func (f *fakeDialer) snapshot() map[string]bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	m := map[string]bool{}
	for k := range f.open {
		m[k] = true
	}
	return m
}

func TestPinnedPlusDiverseExtras(t *testing.T) {
	var gossip []string
	for i := 0; i < 10; i++ {
		gossip = append(gossip, fmt.Sprintf("8.8.%d.%d:8333", i, i)) // all one /16
		gossip = append(gossip, fmt.Sprintf("%d.1.1.1:8333", 20+i))  // ten different /16s
	}
	gossip = append(gossip, "10.0.0.1:8333", "127.0.0.1:8333") // non-routable: ignored
	d := &fakeDialer{gossip: gossip, fail: map[string]bool{}, open: map[string]bool{}}
	spec := chain.Spec{Name: "x", Peers: []string{"1.2.3.4:8333"},
		PeerPolicy: chain.PeerPolicy{Mode: "rotate", Extra: 4, RotateEvery: time.Hour}}
	m := newManager(spec, d, make(chan chain.Announcement, 1), nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go m.run(ctx)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && len(d.snapshot()) < 5 {
		time.Sleep(20 * time.Millisecond)
	}
	open := d.snapshot()
	if !open["1.2.3.4:8333"] {
		t.Fatal("pinned peer not connected")
	}
	if len(open) != 5 {
		t.Fatalf("want 1 pinned + 4 extras, got %v", open)
	}
	groups := map[string]bool{}
	for a := range open {
		if groups[Group(a)] {
			t.Fatalf("two peers in group %s: %v", Group(a), open)
		}
		groups[Group(a)] = true
	}
	for a := range open {
		if a == "10.0.0.1:8333" || a == "127.0.0.1:8333" {
			t.Fatalf("connected to non-routable %s", a)
		}
	}
}

func TestFixedPolicyNoExtras(t *testing.T) {
	d := &fakeDialer{gossip: []string{"20.1.1.1:8333", "21.1.1.1:8333"}, fail: map[string]bool{}, open: map[string]bool{}}
	spec := chain.Spec{Name: "x", Peers: []string{"1.2.3.4:8333"}, PeerPolicy: chain.PeerPolicy{Mode: "fixed"}}
	m := newManager(spec, d, make(chan chain.Announcement, 1), nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go m.run(ctx)
	time.Sleep(300 * time.Millisecond)
	if open := d.snapshot(); len(open) != 1 {
		t.Fatalf("fixed policy should only use pinned peers: %v", open)
	}
}

func TestFailingAddressCoolsDownAndRotationRetires(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	m := newManager(chain.Spec{Name: "x", PeerPolicy: chain.PeerPolicy{Mode: "rotate", Extra: 1, RotateEvery: time.Hour}},
		&fakeDialer{fail: map[string]bool{}, open: map[string]bool{}}, nil, nil)
	m.now = func() time.Time { return now }
	m.book["20.1.1.1:8333"] = &state.Addr{Addr: "20.1.1.1:8333"}
	m.active["20.1.1.1:8333"] = &session{cancel: func() {}, start: now}
	m.ended(context.Background(), ended{addr: "20.1.1.1:8333", err: errors.New("refused")})
	if e := m.book["20.1.1.1:8333"]; e.Fails != 1 || e.Cooldown <= now.Unix() {
		t.Fatalf("failed address not cooled down: %+v", e)
	}
	if m.pick() != "" {
		t.Fatal("cooling-down address was picked")
	}
	// an evicted (connected, then dropped) peer rests for EvictCooldown
	m.book["21.1.1.1:8333"] = &state.Addr{Addr: "21.1.1.1:8333"}
	m.active["21.1.1.1:8333"] = &session{cancel: func() {}, start: now}
	m.pol.EvictCooldown = 30 * time.Minute
	m.ended(context.Background(), ended{addr: "21.1.1.1:8333", connected: true, dur: time.Hour})
	if e := m.book["21.1.1.1:8333"]; e.Cooldown != now.Add(30*time.Minute).Unix() || e.Fails != 0 {
		t.Fatalf("evicted peer: %+v", e)
	}
}
