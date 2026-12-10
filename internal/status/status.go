// Package status is a small process-wide registry of peer connection state,
// written by protocol clients and read by the GUI.
package status

import (
	"sort"
	"sync"
	"time"
)

type Peer struct {
	Chain     string    `json:"chain"`
	Addr      string    `json:"addr"`
	Connected bool      `json:"connected"`
	Since     time.Time `json:"since"`    // connected/disconnected since
	LastMsg   time.Time `json:"last_msg"` // last message received
	Info      string    `json:"info"`     // e.g. user agent / protocol version
	Height    int64     `json:"height"`   // height reported at handshake
	LastErr   string    `json:"last_error"`
	RTT       float64   `json:"rtt"`    // smoothed round-trip time [s], 0 if unknown
	Source    string    `json:"source"` // "pinned" (from config) or "discovered" (gossip)
}

var (
	mu    sync.Mutex
	peers = map[string]*Peer{}
	books = map[string]int{}
)

// SetSource labels a peer as pinned or discovered.
func SetSource(chain, addr, source string) {
	mu.Lock()
	defer mu.Unlock()
	get(chain, addr).Source = source
}

// Remove drops a peer from the display (rotated out or cooled down).
func Remove(chain, addr string) {
	mu.Lock()
	defer mu.Unlock()
	delete(peers, chain+"|"+addr)
}

// SetBookSize records how many addresses a chain's address book holds.
func SetBookSize(chain string, n int) {
	mu.Lock()
	defer mu.Unlock()
	books[chain] = n
}

// BookSizes returns a copy of the address-book sizes.
func BookSizes() map[string]int {
	mu.Lock()
	defer mu.Unlock()
	out := map[string]int{}
	for k, v := range books {
		out[k] = v
	}
	return out
}

func get(chain, addr string) *Peer {
	k := chain + "|" + addr
	p := peers[k]
	if p == nil {
		p = &Peer{Chain: chain, Addr: addr, Since: time.Now()}
		peers[k] = p
	}
	return p
}

// Register lists a configured peer before any connection attempt.
func Register(chain, addr string) {
	mu.Lock()
	defer mu.Unlock()
	get(chain, addr)
}

func Connected(chain, addr, info string, height int64) {
	mu.Lock()
	defer mu.Unlock()
	p := get(chain, addr)
	p.Connected, p.Since, p.Info, p.Height, p.LastErr = true, time.Now(), info, height, ""
}

func Disconnected(chain, addr string, err error) {
	mu.Lock()
	defer mu.Unlock()
	p := get(chain, addr)
	if p.Connected {
		p.Since = time.Now()
	}
	p.Connected = false
	if err != nil {
		p.LastErr = err.Error()
	}
}

func Touch(chain, addr string) {
	mu.Lock()
	defer mu.Unlock()
	get(chain, addr).LastMsg = time.Now()
}

func Snapshot() []Peer {
	mu.Lock()
	defer mu.Unlock()
	out := make([]Peer, 0, len(peers))
	for _, p := range peers {
		out = append(out, *p)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Chain != out[j].Chain {
			return out[i].Chain < out[j].Chain
		}
		return out[i].Addr < out[j].Addr
	})
	return out
}

// SetRTT records a round-trip measurement (smoothed) and returns the
// smoothed value.
func SetRTT(chain, addr string, rtt float64) float64 {
	mu.Lock()
	defer mu.Unlock()
	p := get(chain, addr)
	if p.RTT == 0 {
		p.RTT = rtt
	} else {
		p.RTT += (rtt - p.RTT) * 0.2
	}
	return p.RTT
}
