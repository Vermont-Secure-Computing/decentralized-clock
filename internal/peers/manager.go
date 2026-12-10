// Package peers manages a chain's connections: the user's pinned peers,
// plus (policy "rotate") a few discovered peers drawn from an address book
// that fills from gossip.
//
// Design goals, in order:
//
//  1. The user stays in control. Pinned peers (from the config) are always
//     connected and are never replaced. Discovered peers only ever occupy
//     the extra slots; with policy "fixed" there are none.
//  2. Eclipse resistance. Gossip can come from an attacker, so discovered
//     peers are chosen at random, at most one per network group (/16 IPv4,
//     /32 IPv6) across all connections, and rotated out regularly.
//  3. Good citizenship. A peer that drops us (busy nodes evict idle inbound
//     peers) is rested for a while instead of being hammered; failing
//     addresses back off exponentially; and rotation spreads the small load
//     we add over many nodes rather than parking on a few.
package peers

import (
	"context"
	"math"
	"math/rand"
	"net"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Vermont-Secure-Computing/decentralized-clock/internal/chain"
	"github.com/Vermont-Secure-Computing/decentralized-clock/internal/state"
	"github.com/Vermont-Secure-Computing/decentralized-clock/internal/status"
)

// Dialer is what a protocol provides to the manager.
type Dialer interface {
	// Session connects to addr and runs until the connection ends. It
	// calls connected() after a successful handshake and learn() with any
	// peer addresses the remote node shares.
	Session(ctx context.Context, addr string, out chan<- chain.Announcement, learn func([]string), connected func()) error
	// Addr normalizes "host" or "host:port" with the chain's default port.
	Addr(peer string) string
}

// Store persists address books (implemented by state.Store).
type Store interface {
	GetAddrs(chain string) []state.Addr
	SetAddrs(chain string, a []state.Addr)
}

var (
	storeMu sync.Mutex
	store   Store
)

// SetStore sets where address books are persisted (nil: memory only).
func SetStore(s Store) {
	storeMu.Lock()
	defer storeMu.Unlock()
	store = s
}

func getStore() Store {
	storeMu.Lock()
	defer storeMu.Unlock()
	return store
}

const maxBook = 1000

// Defaults fills unset policy fields.
func Defaults(p chain.PeerPolicy) chain.PeerPolicy {
	if p.Mode == "" {
		p.Mode = "rotate"
	}
	if p.Extra == 0 && p.Mode == "rotate" {
		p.Extra = 4
	}
	if p.RotateEvery == 0 {
		p.RotateEvery = 30 * time.Minute
	}
	if p.EvictCooldown == 0 {
		p.EvictCooldown = 30 * time.Minute
	}
	return p
}

type session struct {
	cancel    context.CancelFunc
	start     time.Time
	pinned    bool
	connected bool
	rotated   bool
}

type ended struct {
	addr      string
	err       error
	connected bool
	dur       time.Duration
}

type manager struct {
	spec   chain.Spec
	pol    chain.PeerPolicy
	d      Dialer
	out    chan<- chain.Announcement
	now    func() time.Time
	rng    *rand.Rand
	book   map[string]*state.Addr
	active map[string]*session
	pinned map[string]bool
	retry  map[string]time.Duration // pinned-peer backoff
	events chan ended
	learn  chan []string
	conn   chan string
	wake   chan string // pinned peer due for reconnect
	store  Store
}

// Run manages connections for one chain until ctx ends.
func Run(ctx context.Context, spec chain.Spec, d Dialer, out chan<- chain.Announcement) {
	m := newManager(spec, d, out, getStore())
	m.run(ctx)
}

func newManager(spec chain.Spec, d Dialer, out chan<- chain.Announcement, st Store) *manager {
	m := &manager{spec: spec, pol: Defaults(spec.PeerPolicy), d: d, out: out, now: time.Now,
		rng: rand.New(rand.NewSource(time.Now().UnixNano())), book: map[string]*state.Addr{},
		active: map[string]*session{}, pinned: map[string]bool{}, retry: map[string]time.Duration{},
		events: make(chan ended, 16), learn: make(chan []string, 64), conn: make(chan string, 16),
		wake: make(chan string, 16), store: st}
	if st != nil {
		for _, a := range st.GetAddrs(spec.Name) {
			a := a
			m.book[a.Addr] = &a
		}
	}
	for _, p := range spec.Peers {
		m.pinned[d.Addr(p)] = true
	}
	return m
}

func (m *manager) run(ctx context.Context) {
	for a := range m.pinned {
		m.start(ctx, a, true)
	}
	fill := time.NewTicker(10 * time.Second)
	defer fill.Stop()
	rot := time.NewTicker(m.pol.RotateEvery)
	defer rot.Stop()
	save := time.NewTicker(time.Minute)
	defer save.Stop()
	m.fill(ctx)
	for {
		select {
		case <-ctx.Done():
			m.persist()
			return
		case a := <-m.conn:
			if s := m.active[a]; s != nil {
				s.connected = true
				if e := m.book[a]; e != nil {
					e.LastOK, e.LastHeard, e.Fails = m.now().Unix(), m.now().Unix(), 0
				}
			}
		case ev := <-m.events:
			m.ended(ctx, ev)
		case a := <-m.wake:
			if m.active[a] == nil {
				m.start(ctx, a, true)
			}
		case addrs := <-m.learn:
			m.heard(addrs)
			m.fill(ctx)
		case <-fill.C:
			m.fill(ctx)
		case <-rot.C:
			m.rotate()
		case <-save.C:
			m.persist()
		}
	}
}

func (m *manager) start(ctx context.Context, addr string, pinned bool) {
	sctx, cancel := context.WithCancel(ctx)
	m.active[addr] = &session{cancel: cancel, start: m.now(), pinned: pinned}
	src := "discovered"
	if pinned {
		src = "pinned"
	}
	status.Register(m.spec.Name, addr)
	status.SetSource(m.spec.Name, addr, src)
	if e := m.book[addr]; e != nil {
		e.LastTry = m.now().Unix()
	}
	go func() {
		start := time.Now()
		var connected bool
		err := m.d.Session(sctx, addr, m.out,
			func(a []string) {
				select {
				case m.learn <- a:
				default: // drop gossip under load
				}
			},
			func() {
				connected = true
				select {
				case m.conn <- addr:
				case <-sctx.Done():
				}
			})
		status.Disconnected(m.spec.Name, addr, err)
		select {
		case m.events <- ended{addr: addr, err: err, connected: connected, dur: time.Since(start)}:
		case <-ctx.Done():
		}
	}()
}

func (m *manager) ended(ctx context.Context, ev ended) {
	s := m.active[ev.addr]
	delete(m.active, ev.addr)
	if ctx.Err() != nil || s == nil {
		return
	}
	now := m.now()
	if s.pinned {
		// Always come back to pinned peers; rest a little if they dropped
		// us after a good session, back off if they keep failing.
		d := m.retry[ev.addr]
		switch {
		case ev.connected && ev.dur > time.Minute:
			d = time.Minute
		case d == 0:
			d = 5 * time.Second
		default:
			d = time.Duration(math.Min(float64(2*d), float64(5*time.Minute)))
		}
		m.retry[ev.addr] = d
		a := ev.addr
		time.AfterFunc(d, func() {
			select {
			case m.wake <- a:
			case <-ctx.Done():
			}
		})
		return
	}
	e := m.book[ev.addr]
	if e == nil {
		e = &state.Addr{Addr: ev.addr, FirstSeen: now.Unix()}
		m.book[ev.addr] = e
	}
	switch {
	case s.rotated:
		e.Cooldown = now.Add(m.pol.RotateEvery).Unix() // let others have a turn
	case ev.connected:
		e.Cooldown = now.Add(m.pol.EvictCooldown).Unix() // it dropped us: don't hammer it
	default:
		e.Fails++
		back := time.Duration(math.Min(float64(time.Minute)*math.Pow(2, float64(e.Fails-1)), float64(6*time.Hour)))
		e.Cooldown = now.Add(back).Unix()
	}
	status.Remove(m.spec.Name, ev.addr)
	m.fill(ctx)
}

// heard records gossiped addresses.
func (m *manager) heard(addrs []string) {
	now := m.now().Unix()
	for _, a := range addrs {
		if !Routable(a) {
			continue
		}
		e := m.book[a]
		if e == nil {
			e = &state.Addr{Addr: a, FirstSeen: now}
			m.book[a] = e
		}
		e.LastHeard = now
		e.Heard++
	}
	m.trim()
	status.SetBookSize(m.spec.Name, len(m.book))
}

// trim keeps the book bounded, dropping first the addresses never reached
// and least recently heard of.
func (m *manager) trim() {
	if len(m.book) <= maxBook {
		return
	}
	es := make([]*state.Addr, 0, len(m.book))
	for _, e := range m.book {
		es = append(es, e)
	}
	sort.Slice(es, func(i, j int) bool {
		if (es[i].LastOK > 0) != (es[j].LastOK > 0) {
			return es[i].LastOK > 0
		}
		return es[i].LastHeard > es[j].LastHeard
	})
	for _, e := range es[maxBook:] {
		if !m.pinned[e.Addr] && m.active[e.Addr] == nil {
			delete(m.book, e.Addr)
		}
	}
}

func (m *manager) extras() int {
	n := 0
	for _, s := range m.active {
		if !s.pinned {
			n++
		}
	}
	return n
}

// fill opens discovered connections up to the policy's extra slots.
func (m *manager) fill(ctx context.Context) {
	if m.pol.Mode != "rotate" {
		return
	}
	for m.extras() < m.pol.Extra {
		a := m.pick()
		if a == "" {
			return
		}
		m.start(ctx, a, false)
	}
}

// pick chooses a random eligible address in a network group not already
// used, preferring (half the time) addresses that have worked before.
func (m *manager) pick() string {
	used := map[string]bool{}
	for a := range m.active {
		used[Group(a)] = true
	}
	now := m.now().Unix()
	var tried, fresh []string
	for a, e := range m.book {
		if m.pinned[a] || m.active[a] != nil || e.Cooldown > now || used[Group(a)] {
			continue
		}
		if e.LastOK > 0 {
			tried = append(tried, a)
		} else {
			fresh = append(fresh, a)
		}
	}
	sort.Strings(tried) // deterministic order before random choice
	sort.Strings(fresh)
	switch {
	case len(tried) > 0 && (len(fresh) == 0 || m.rng.Intn(2) == 0):
		return tried[m.rng.Intn(len(tried))]
	case len(fresh) > 0:
		return fresh[m.rng.Intn(len(fresh))]
	}
	return ""
}

// rotate retires the longest-connected discovered peer, if there is an
// eligible replacement, so connections spread over the network over time.
func (m *manager) rotate() {
	if m.pol.Mode != "rotate" || m.pick() == "" {
		return
	}
	var oldest string
	var t time.Time
	for a, s := range m.active {
		if !s.pinned && !s.rotated && (oldest == "" || s.start.Before(t)) {
			oldest, t = a, s.start
		}
	}
	if oldest != "" {
		m.active[oldest].rotated = true
		m.active[oldest].cancel()
	}
}

func (m *manager) persist() {
	status.SetBookSize(m.spec.Name, len(m.book))
	if m.store == nil {
		return
	}
	es := make([]state.Addr, 0, len(m.book))
	for _, e := range m.book {
		if !m.pinned[e.Addr] {
			es = append(es, *e)
		}
	}
	sort.Slice(es, func(i, j int) bool { return es[i].Addr < es[j].Addr })
	m.store.SetAddrs(m.spec.Name, es)
}

// Group is the network group used for diversity: /16 for IPv4, /32 for IPv6.
func Group(addr string) string {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return strings.ToLower(host)
	}
	if v4 := ip.To4(); v4 != nil {
		return net.IP(v4).Mask(net.CIDRMask(16, 32)).String()
	}
	return ip.Mask(net.CIDRMask(32, 128)).String()
}

// Routable reports whether a gossiped address is worth keeping: a public IP
// with a non-zero port.
func Routable(addr string) bool {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || port == "0" || port == "" {
		return false
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	return !(ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() || ip.IsLinkLocalUnicast() ||
		ip.IsMulticast() || ip.IsLinkLocalMulticast() || ip.IsInterfaceLocalMulticast())
}
