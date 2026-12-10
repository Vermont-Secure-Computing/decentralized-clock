// Package gui serves a local web dashboard: big PoW clock, comparison with
// the system clock, estimated error, streams, peers and recent blocks.
// Everything is embedded; no external assets are loaded.
package gui

import (
	"embed"
	"encoding/json"
	"io/fs"
	"math"
	"net/http"
	"sort"
	"sync"
	"time"

	"github.com/Vermont-Secure-Computing/decentralized-clock/internal/arrivals"
	"github.com/Vermont-Secure-Computing/decentralized-clock/internal/estimator"
	"github.com/Vermont-Secure-Computing/decentralized-clock/internal/status"
)

//go:embed web
var webFS embed.FS

type Server struct {
	Estimate  func() estimator.Result
	PeerStats func() []arrivals.PeerStat
	LocalNow  func() float64
	Window    time.Duration
	Config    string // config file path, shown in the header
	Demo      bool   // any chain uses the synthetic "sim" protocol
	Version   string

	mu      sync.Mutex
	blocks  []arrivals.Observation // newest last
	history []histPoint
	lastH   time.Time
}

type histPoint struct {
	T      float64             `json:"t"`      // PoW time (or system time before lock), unix seconds
	Offset *float64            `json:"offset"` // system clock minus PoW time [s]
	Sigma  *float64            `json:"sigma"`  // PoW clock uncertainty [s]
	Biases map[string]*float64 `json:"biases"` // each stream's view relative to the consensus [s]
}

// Sample appends a point to the offset history. Called on a timer by the
// daemon, so the chart has data even when no browser is watching.
func (s *Server) Sample() {
	res := s.Estimate()
	sys := float64(time.Now().UnixNano()) / 1e9
	var offset *float64
	t := sys
	if !math.IsNaN(res.Correction) {
		pt := s.LocalNow() + res.Correction
		off := sys - pt
		offset, t = &off, pt
	}
	biases := map[string]*float64{}
	for _, st := range res.Streams {
		if !st.Seed && !st.Rejected {
			biases[st.Name] = f(st.Bias)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.history = append(s.history, histPoint{t, offset, f(res.CorrSigma), biases})
	if len(s.history) > 8640 { // one day at 10 s
		s.history = s.history[len(s.history)-8640:]
	}
}

// AddBlock records a newly observed block for the "recent blocks" panel.
func (s *Server) AddBlock(o arrivals.Observation) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.blocks = append(s.blocks, o)
	if len(s.blocks) > 200 {
		s.blocks = s.blocks[len(s.blocks)-200:]
	}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	sub, _ := fs.Sub(webFS, "web")
	mux.Handle("/", http.FileServer(http.FS(sub)))
	mux.HandleFunc("/api/state", s.state)
	return mux
}

// f converts NaN/Inf to null for JSON.
func f(x float64) *float64 {
	if math.IsNaN(x) || math.IsInf(x, 0) {
		return nil
	}
	return &x
}

type streamJSON struct {
	Name       string   `json:"name"`
	Blocks     int      `json:"blocks"`
	RatePPM    *float64 `json:"rate_ppm"`
	RateSigma  *float64 `json:"rate_sigma_ppm"`
	StampPPM   *float64 `json:"stamp_ppm"`
	StampSigma *float64 `json:"stamp_sigma_ppm"`
	Correction *float64 `json:"correction"`
	CorrSigma  *float64 `json:"correction_sigma"`
	Rejected   bool     `json:"rejected"`
	Seed       bool     `json:"seed"`
	Bias       *float64 `json:"bias"`
	BiasSigma  *float64 `json:"bias_sigma"`
	Noise      *float64 `json:"noise"`
	Gated      int      `json:"gated"`
}

type peerJSON struct {
	status.Peer
	Announced int      `json:"announced"`
	First     int      `json:"first"`
	MeanLag   *float64 `json:"mean_lag"`
}

type blockJSON struct {
	Stream    string  `json:"stream"`
	Hash      string  `json:"hash"`
	Arrival   float64 `json:"arrival_local"`
	Timestamp float64 `json:"header_timestamp"`
	FirstPeer string  `json:"first_peer"`
}

func (s *Server) state(w http.ResponseWriter, r *http.Request) {
	res := s.Estimate()
	sys := float64(time.Now().UnixNano()) / 1e9
	local := s.LocalNow()

	out := map[string]any{
		"system_time":      sys,
		"local_time":       local,
		"window_s":         s.Window.Seconds(),
		"correction":       f(res.Correction),
		"correction_sigma": f(res.CorrSigma),
		"stamp_ppm":        f(res.StampY * 1e6),
		"stamp_sigma_ppm":  f(res.StampSigma * 1e6),
		"rate_ppm":         f(res.RateY * 1e6),
		"rate_sigma_ppm":   f(res.RateSigma * 1e6),
		"seed_only":        res.SeedOnly,
		"status":           res.Status,
		"consistency":      f(res.Consistency),
		"healthy":          res.Healthy,
		"quarantined":      res.Quarantined,
		"blocks_hour":      res.BlocksHour,
		"config":           s.Config,
		"demo":             s.Demo,
		"version":          s.Version,
	}
	var powTime, offset *float64
	if !math.IsNaN(res.Correction) {
		pt := local + res.Correction
		powTime = &pt
		off := sys - pt
		offset = &off
	}
	out["pow_time"] = powTime
	out["system_offset"] = offset

	streams := make([]streamJSON, 0, len(res.Streams))
	for _, st := range res.Streams {
		streams = append(streams, streamJSON{st.Name, st.Blocks, f(st.RateY * 1e6), f(st.RateSigma * 1e6),
			f(st.StampY * 1e6), f(st.StampSigma * 1e6), f(st.Correction), f(st.CorrSigma), st.Rejected, st.Seed,
			f(st.Bias), f(st.BiasSigma), f(st.Noise), st.Gated})
	}
	out["streams"] = streams

	stats := map[string]arrivals.PeerStat{}
	for _, p := range s.PeerStats() {
		stats[p.Chain+"|"+p.Peer] = p
	}
	var peers []peerJSON
	for _, p := range status.Snapshot() {
		pj := peerJSON{Peer: p}
		if st, ok := stats[p.Chain+"|"+p.Addr]; ok {
			pj.Announced, pj.First, pj.MeanLag = st.Announced, st.First, f(st.MeanLag)
		}
		peers = append(peers, pj)
	}
	out["peers"] = peers
	out["address_books"] = status.BookSizes()

	s.mu.Lock()
	var blocks []blockJSON
	for i := len(s.blocks) - 1; i >= 0 && len(blocks) < 15; i-- {
		b := s.blocks[i]
		blocks = append(blocks, blockJSON{b.Stream, b.Hash, b.Local, b.Timestamp, b.FirstPeer})
	}
	hist := append([]histPoint(nil), s.history...)
	s.mu.Unlock()
	sort.SliceStable(blocks, func(i, j int) bool { return blocks[i].Arrival > blocks[j].Arrival })
	out["blocks"] = blocks
	out["history"] = hist

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(out)
}
