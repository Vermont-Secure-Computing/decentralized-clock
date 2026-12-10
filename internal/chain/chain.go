// Package chain defines the plug-in boundary of the clock.
//
// Two layers of pluggability:
//
//   - Protocols are code. A protocol (Bitcoin wire, Kaspa gRPC, Monero Levin,
//     ...) implements Client and registers a Factory under a name in an init()
//     function. cmd/powclock/protocols.go blank-imports every protocol package.
//
//   - Chains are data. A chain is a Spec: a protocol name, timing parameters,
//     the user's peers, and protocol-specific parameters (magic bytes, header
//     format, ...). Built-in presets live in presets.go, but any chain that
//     speaks an existing protocol can be defined entirely in the config file.
package chain

import (
	"context"
	"fmt"
	"os"
	"sort"
	"sync"
	"time"
)

// Header is the protocol-independent part of a block header that the clock uses.
type Header struct {
	Hash      string    // block hash, conventional display hex
	Timestamp time.Time // miner-written timestamp
	Version   int32     // used to split multi-algorithm chains into substreams
	Bits      uint32    // compact difficulty target (informational for now)
}

// Announcement is one peer telling us about one block.
// Header is nil when the peer only announced the hash (e.g. a Bitcoin "inv").
type Announcement struct {
	Chain  string
	Peer   string
	Hash   string
	Header *Header
	Local  float64 // local clock reading at receipt, seconds (see localclock)
	// Seed marks the current chain tip fetched on demand at connect time
	// (catch-up), not a live announcement. Its arrival time says nothing
	// about when the block was mined; only its timestamp is used, to seed
	// the clock at boot.
	Seed bool
}

// Substream splits one chain into independent oscillators by header version bits
// (e.g. DigiByte's five mining algorithms, each with its own difficulty).
type Substream struct {
	Name           string
	Mask, Value    uint32
	Group          string
	TargetInterval time.Duration
}

// Spec fully describes a chain to the clock.
type Spec struct {
	Name           string
	Protocol       string
	Group          string        // hashrate group: chains sharing hashpower share a group
	TargetInterval time.Duration // difficulty controller's target block interval
	RateSysSigma   float64       // systematic fractional rate noise (difficulty lag), rate mode
	Weight         float64       // definition weight of this chain in PoW time (default 1); split across substreams
	TimestampSigma float64       // rough header-timestamp noise [s], for documentation/defaults
	Peers          []string
	PeerPolicy     PeerPolicy
	ResumeHash     string // last known tip hash from the state file ("" if none)
	ResumeTime     int64  // its header timestamp, unix seconds
	Substreams     []Substream
	Params         map[string]any // protocol-specific
}

// PeerPolicy governs connections beyond the user's pinned peers.
type PeerPolicy struct {
	Mode          string        // "rotate": add discovered peers in extra slots; "fixed": pinned only
	Extra         int           // discovered-peer slots
	RotateEvery   time.Duration // swap the longest-connected discovered peer this often
	EvictCooldown time.Duration // rest a peer this long after it drops us
}

// Client connects to a chain's peers and reports announcements until ctx ends.
type Client interface {
	Run(ctx context.Context, out chan<- Announcement)
}

// PeerInfo is what a quick probe learns about a candidate peer.
type PeerInfo struct {
	Addr      string
	UserAgent string
	Height    int64
	Protocol  int64
	RTT       time.Duration
}

// Prober is optionally implemented by a Client so `powclock discover` can
// vet candidate peers (handshake only, then disconnect).
type Prober interface {
	Probe(ctx context.Context, addr string) (PeerInfo, error)
}

// Factory builds a Client for a Spec. now returns the local clock reading.
type Factory func(spec Spec, now func() float64) (Client, error)

var (
	mu       sync.RWMutex
	registry = map[string]Factory{}
)

// Register makes a protocol available. Call from the protocol package's init().
func Register(protocol string, f Factory) {
	mu.Lock()
	defer mu.Unlock()
	if _, dup := registry[protocol]; dup {
		panic("chain: protocol registered twice: " + protocol)
	}
	registry[protocol] = f
}

// New builds a Client for spec using its registered protocol.
func New(spec Spec, now func() float64) (Client, error) {
	mu.RLock()
	f, ok := registry[spec.Protocol]
	mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("chain %q: unknown protocol %q (available: %v)", spec.Name, spec.Protocol, Protocols())
	}
	return f(spec, now)
}

// Protocols lists registered protocol names.
func Protocols() []string {
	mu.RLock()
	defer mu.RUnlock()
	var out []string
	for k := range registry {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Streams returns the oscillators this chain contributes: the chain itself,
// or one per substream if it is split.
func (s Spec) Streams() []Stream {
	if len(s.Substreams) == 0 {
		return []Stream{{Name: s.Name, Group: s.Group, TargetInterval: s.TargetInterval, RateSysSigma: s.RateSysSigma, TimestampSigma: s.TimestampSigma, Weight: s.weight()}}
	}
	out := make([]Stream, 0, len(s.Substreams))
	for _, sub := range s.Substreams {
		g := sub.Group
		if g == "" {
			g = s.Group + "/" + sub.Name
		}
		out = append(out, Stream{Name: s.Name + "/" + sub.Name, Group: g, TargetInterval: sub.TargetInterval, RateSysSigma: s.RateSysSigma, TimestampSigma: s.TimestampSigma, Weight: s.weight() / float64(len(s.Substreams))})
	}
	return out
}

func (s Spec) weight() float64 {
	if s.Weight > 0 {
		return s.Weight
	}
	return 1
}

// StreamFor resolves which stream a header belongs to ("" if it matches no substream).
func (s Spec) StreamFor(h *Header) string {
	if len(s.Substreams) == 0 {
		return s.Name
	}
	for _, sub := range s.Substreams {
		if uint32(h.Version)&sub.Mask == sub.Value {
			return s.Name + "/" + sub.Name
		}
	}
	return ""
}

// Stream is one oscillator as seen by the estimator.
type Stream struct {
	Name           string
	Group          string
	TargetInterval time.Duration
	RateSysSigma   float64
	TimestampSigma float64 // prior timestamp noise [s], used until a stream has enough blocks to measure its own
	Weight         float64 // share in the definition of PoW time (biases' weighted mean is zero)
}

// Debug is true when POWCLOCK_DEBUG is set; protocols log every message.
var Debug = os.Getenv("POWCLOCK_DEBUG") != ""
