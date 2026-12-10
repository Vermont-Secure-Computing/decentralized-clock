// Package arrivals turns raw peer announcements into one observation per
// block: the earliest local arrival time across all of the user's peers,
// paired with the header timestamp. A peer can delay a block but cannot
// deliver it before it exists, so the minimum is the honest estimate.
package arrivals

import (
	"sync"

	"github.com/Vermont-Secure-Computing/decentralized-clock/internal/chain"
)

// Observation is what the estimator consumes.
type Observation struct {
	Stream    string // chain or chain/substream
	Chain     string
	Hash      string
	Local     float64 // earliest local arrival [s]
	Timestamp float64 // header timestamp [s, unix]
	FirstPeer string
}

type entry struct {
	local     float64
	firstPeer string
	header    *chain.Header
	emitted   bool
	seen      map[string]bool
}

// PeerStat tracks how late each peer typically is relative to the earliest.
type PeerStat struct {
	Chain     string
	Peer      string
	Announced int
	First     int
	MeanLag   float64 // EWMA of (peer arrival - earliest arrival) [s]
}

type Book struct {
	mu      sync.Mutex
	specs   map[string]chain.Spec
	entries map[string]*entry // chain|hash
	peers   map[string]*PeerStat
	order   []string // insertion order, for pruning
	maxKeep int
}

func NewBook(specs []chain.Spec) *Book {
	m := map[string]chain.Spec{}
	for _, s := range specs {
		m[s.Name] = s
	}
	return &Book{specs: m, entries: map[string]*entry{}, peers: map[string]*PeerStat{}, maxKeep: 200000}
}

// Add records an announcement. It returns an Observation the first time a
// block has both an arrival time and a header.
func (b *Book) Add(a chain.Announcement) (Observation, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	key := a.Chain + "|" + a.Hash
	e := b.entries[key]
	if e == nil {
		e = &entry{local: a.Local, firstPeer: a.Peer, seen: map[string]bool{}}
		b.entries[key] = e
		b.order = append(b.order, key)
		b.prune()
	}
	if a.Local < e.local {
		e.local, e.firstPeer = a.Local, a.Peer
	}
	if !e.seen[a.Peer] {
		e.seen[a.Peer] = true
		ps := b.peer(a.Chain, a.Peer)
		ps.Announced++
		lag := a.Local - e.local
		if lag == 0 {
			ps.First++
		}
		ps.MeanLag += (lag - ps.MeanLag) * 0.05
	}
	if a.Header != nil && e.header == nil {
		e.header = a.Header
	}
	if e.header == nil || e.emitted {
		return Observation{}, false
	}
	spec := b.specs[a.Chain]
	stream := spec.StreamFor(e.header)
	if stream == "" {
		return Observation{}, false
	}
	e.emitted = true
	return Observation{
		Stream:    stream,
		Chain:     a.Chain,
		Hash:      a.Hash,
		Local:     e.local,
		Timestamp: float64(e.header.Timestamp.Unix()),
		FirstPeer: e.firstPeer,
	}, true
}

func (b *Book) peer(chainName, peer string) *PeerStat {
	k := chainName + "|" + peer
	p := b.peers[k]
	if p == nil {
		p = &PeerStat{Chain: chainName, Peer: peer}
		b.peers[k] = p
	}
	return p
}

func (b *Book) prune() {
	for len(b.order) > b.maxKeep {
		delete(b.entries, b.order[0])
		b.order = b.order[1:]
	}
}

// Peers returns a snapshot of per-peer statistics.
func (b *Book) Peers() []PeerStat {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]PeerStat, 0, len(b.peers))
	for _, p := range b.peers {
		out = append(out, *p)
	}
	return out
}
