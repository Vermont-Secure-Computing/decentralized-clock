// Package estimator implements the windowed clock estimators validated in
// sim/powclock_sim.py:
//
//   - rate mode: fractional frequency error from block counts and target
//     intervals only (trusts nobody's clock);
//   - timestamp mode: linear fit of header timestamps against local arrival,
//     giving frequency and time (a PoW-weighted consensus of miner clocks).
//
// Streams are combined by inverse variance with iterative k-sigma rejection,
// so a stream whose peers are being delayed is dropped rather than followed.
package estimator

import (
	"math"
	"sort"
	"sync"

	"github.com/Vermont-Secure-Computing/decentralized-clock/internal/chain"
)

type obs struct{ x, u float64 } // x = local reading, u = timestamp - x

type series struct {
	stream chain.Stream
	obs    []obs // sorted by x (arrivals come in order; insertion keeps it sorted)
}

// Config tunes the estimator.
type Config struct {
	Window    float64 // averaging window [s]
	RejectK   float64 // k-sigma rejection threshold
	TimeFloor float64 // systematic floor on per-stream time error [s] (peer latency)
	MinBlocks int     // minimum blocks in window for a stream to count
	Start     float64 // local reading when observation began (partial first window)
}

func DefaultConfig(window float64) Config {
	return Config{Window: window, RejectK: 5, TimeFloor: 0.5, MinBlocks: 5}
}

type Estimator struct {
	mu     sync.Mutex
	cfg    Config
	series map[string]*series
	seeds  map[string]seed
}

// seed is a boot-time estimate from one chain's current tip.
type seed struct {
	ts, local, T, sigma float64
}

func New(cfg Config, streams []chain.Stream) *Estimator {
	e := &Estimator{cfg: cfg, series: map[string]*series{}, seeds: map[string]seed{}}
	for _, s := range streams {
		e.series[s.Name] = &series{stream: s}
	}
	return e
}

// Add records one block observation.
func (e *Estimator) Add(stream string, local, timestamp float64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	s := e.series[stream]
	if s == nil {
		return
	}
	o := obs{x: local, u: timestamp - local}
	i := sort.Search(len(s.obs), func(i int) bool { return s.obs[i].x > local })
	s.obs = append(s.obs, obs{})
	copy(s.obs[i+1:], s.obs[i:])
	s.obs[i] = o
}

// Seed records a chain tip fetched at connect time. The age of the newest
// block when we connect is exponential with mean T (memoryless), so
//
//	true time at local reading x  ~  ts + T,   variance T^2 + sigma_ts^2.
//
// Keeps the newest tip per chain; for the same tip, the earliest receipt.
func (e *Estimator) Seed(chain string, local, ts, T, tsSigma float64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	old, ok := e.seeds[chain]
	if ok && (old.ts > ts || (old.ts == ts && old.local <= local)) {
		return
	}
	e.seeds[chain] = seed{ts: ts, local: local, T: T, sigma: tsSigma}
}

// StreamResult is one stream's contribution.
type StreamResult struct {
	Name       string
	Blocks     int
	RateY      float64 // fractional frequency error, rate mode (NaN if unavailable)
	RateSigma  float64
	StampY     float64 // fractional frequency error, timestamp mode
	StampSigma float64
	Correction float64 // estimated (true - local) at now [s]
	CorrSigma  float64
	Rejected   bool // rejected from the timestamp-mode time combination
	Seed       bool // a boot-time tip seed, not a live stream
}

// Result is the ensemble estimate.
type Result struct {
	Now        float64
	RateY      float64
	RateSigma  float64
	StampY     float64
	StampSigma float64
	Correction float64 // add to the local reading to get estimated true time
	CorrSigma  float64
	SeedOnly   bool // the time estimate rests only on boot-time tip seeds
	Streams    []StreamResult
}

// Estimate computes the ensemble over [now-Window, now] and prunes old data.
func (e *Estimator) Estimate(now float64) Result {
	e.mu.Lock()
	defer e.mu.Unlock()
	x0 := math.Max(now-e.cfg.Window, e.cfg.Start)
	W := now - x0
	if W <= 0 {
		W, x0 = 1e-9, now
	}
	res := Result{Now: now}
	var rateV, stampV, corrV []est
	names := make([]string, 0, len(e.series))
	for k := range e.series {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, name := range names {
		s := e.series[name]
		// prune anything older than 2 windows
		cut := sort.Search(len(s.obs), func(i int) bool { return s.obs[i].x >= now-2*e.cfg.Window })
		s.obs = s.obs[cut:]
		i := sort.Search(len(s.obs), func(i int) bool { return s.obs[i].x >= x0 })
		win := s.obs[i:]
		sr := StreamResult{Name: name, Blocks: len(win), RateY: math.NaN(), StampY: math.NaN(), Correction: math.NaN()}
		if len(win) >= e.cfg.MinBlocks {
			T := s.stream.TargetInterval.Seconds()
			n := float64(len(win))
			sr.RateY = W/(n*T) - 1
			sys := s.stream.RateSysSigma
			sr.RateSigma = math.Sqrt(1/n + sys*sys)
			rateV = append(rateV, est{sr.RateY, sr.RateSigma * sr.RateSigma, len(res.Streams)})

			y, vy, c, vc, ok := fit(win, now)
			if ok {
				sr.StampY, sr.StampSigma = y, math.Sqrt(vy)
				sr.Correction, sr.CorrSigma = c, math.Sqrt(vc)
				fl := e.cfg.TimeFloor / W
				stampV = append(stampV, est{y, vy + fl*fl, len(res.Streams)})
				corrV = append(corrV, est{c, vc + e.cfg.TimeFloor*e.cfg.TimeFloor, len(res.Streams)})
			}
		}
		res.Streams = append(res.Streams, sr)
	}
	liveTime := len(corrV)
	seedNames := make([]string, 0, len(e.seeds))
	for k := range e.seeds {
		seedNames = append(seedNames, k)
	}
	sort.Strings(seedNames)
	for _, name := range seedNames {
		sd := e.seeds[name]
		c := sd.ts + sd.T - sd.local
		v := sd.T*sd.T + sd.sigma*sd.sigma
		res.Streams = append(res.Streams, StreamResult{Name: name + " (tip seed)", RateY: math.NaN(), StampY: math.NaN(),
			Correction: c, CorrSigma: math.Sqrt(v), Seed: true})
		corrV = append(corrV, est{c, v, len(res.Streams) - 1})
	}
	res.SeedOnly = liveTime == 0 && len(corrV) > 0
	var rej []int
	res.RateY, res.RateSigma, _ = combine(rateV, e.cfg.RejectK)
	res.StampY, res.StampSigma, _ = combine(stampV, e.cfg.RejectK)
	res.Correction, res.CorrSigma, rej = combine(corrV, e.cfg.RejectK)
	for _, i := range rej {
		res.Streams[i].Rejected = true
	}
	return res
}

// fit regresses u = a + b x; true time ~= x + a + b x.
func fit(win []obs, now float64) (y, vy, corr, vcorr float64, ok bool) {
	n := float64(len(win))
	if n < 5 {
		return
	}
	var sx, su float64
	for _, o := range win {
		sx += o.x
		su += o.u
	}
	xm, um := sx/n, su/n
	var sxx, sxu float64
	for _, o := range win {
		dx := o.x - xm
		sxx += dx * dx
		sxu += dx * (o.u - um)
	}
	if sxx <= 0 {
		return
	}
	b := sxu / sxx
	var rss float64
	for _, o := range win {
		r := o.u - um - b*(o.x-xm)
		rss += r * r
	}
	s2 := rss / (n - 2)
	y = 1/(1+b) - 1
	vy = s2 / sxx
	corr = um + b*(now-xm)
	vcorr = s2 * (1/n + (now-xm)*(now-xm)/sxx)
	return y, vy, corr, vcorr, true
}

type est struct {
	v, variance float64
	idx         int
}

// combine: inverse-variance mean with iterative k-sigma rejection.
// Returns the mean, its sigma, and the stream indices rejected.
func combine(es []est, k float64) (float64, float64, []int) {
	ok := make([]bool, len(es))
	for i, e := range es {
		ok[i] = !math.IsNaN(e.v) && e.variance > 0 && !math.IsInf(e.variance, 0)
	}
	var rejected []int
	for {
		var sw, swv float64
		cnt := 0
		for i, e := range es {
			if ok[i] {
				w := 1 / e.variance
				sw += w
				swv += w * e.v
				cnt++
			}
		}
		if cnt == 0 {
			return math.NaN(), math.Inf(1), rejected
		}
		m := swv / sw
		if cnt < 3 {
			return m, math.Sqrt(1 / sw), rejected
		}
		worst, wz := -1, 0.0
		for i, e := range es {
			if ok[i] {
				if z := math.Abs(e.v-m) / math.Sqrt(e.variance); z > wz {
					worst, wz = i, z
				}
			}
		}
		if wz < k {
			return m, math.Sqrt(1 / sw), rejected
		}
		ok[worst] = false
		rejected = append(rejected, es[worst].idx)
	}
}
