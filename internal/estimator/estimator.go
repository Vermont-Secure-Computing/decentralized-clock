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
	FreqPrior float64 // assumed frequency error bound before any stream can measure it
}

func DefaultConfig(window float64) Config {
	return Config{Window: window, RejectK: 5, TimeFloor: 0.5, MinBlocks: 5, FreqPrior: 1e-4}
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
	var rateV, corrV []est
	names := make([]string, 0, len(e.series))
	for k := range e.series {
		names = append(names, k)
	}
	sort.Strings(names)
	// Pass 1: per-stream rate estimate and robust timestamp fit (own slope).
	type perStream struct {
		win    []obs // inliers used for the offset
		s2     float64
		fitted bool
	}
	ps := make([]perStream, 0, len(names))
	var slopeV []est // slope b of u = a + b x, one per fitted stream
	for _, name := range names {
		s := e.series[name]
		// prune anything older than 2 windows
		cut := sort.Search(len(s.obs), func(i int) bool { return s.obs[i].x >= now-2*e.cfg.Window })
		s.obs = s.obs[cut:]
		i := sort.Search(len(s.obs), func(i int) bool { return s.obs[i].x >= x0 })
		win := s.obs[i:]
		sr := StreamResult{Name: name, Blocks: len(win), RateY: math.NaN(), StampY: math.NaN(), Correction: math.NaN()}
		p := perStream{win: win}
		if len(win) >= e.cfg.MinBlocks {
			T := s.stream.TargetInterval.Seconds()
			n := float64(len(win))
			sr.RateY = W/(n*T) - 1
			sys := s.stream.RateSysSigma
			sr.RateSigma = math.Sqrt(1/n + sys*sys)
			rateV = append(rateV, est{sr.RateY, sr.RateSigma * sr.RateSigma, len(res.Streams)})

			if inl, b, vb, s2, ok := robustFit(win); ok {
				sr.StampY, sr.StampSigma = 1/(1+b)-1, math.Sqrt(vb)
				fl := e.cfg.TimeFloor / W
				slopeV = append(slopeV, est{b, vb + fl*fl, len(res.Streams)})
				p = perStream{win: inl, s2: s2, fitted: true}
			}
		}
		if !p.fitted {
			sig := s.stream.TimestampSigma
			if sig <= 0 {
				sig = 30
			}
			p.s2 = sig * sig
		}
		ps = append(ps, p)
		res.Streams = append(res.Streams, sr)
	}

	// The frequency error belongs to the local oscillator, so all streams
	// share one slope. Without enough data yet, assume |y| <~ FreqPrior.
	bC, vbC := 0.0, e.cfg.FreqPrior*e.cfg.FreqPrior
	if len(slopeV) > 0 {
		var sb float64
		bC, sb, _ = combine(slopeV, e.cfg.RejectK)
		vbC = sb * sb
	}
	res.StampY, res.StampSigma = 1/(1+bC)-1, math.Sqrt(vbC)
	if len(slopeV) == 0 {
		res.StampY, res.StampSigma = math.NaN(), math.Inf(1)
	}

	// Pass 2: every stream with at least one block contributes an offset,
	// using the shared slope. One Bitcoin block counts for little, but counts.
	for k, p := range ps {
		n := float64(len(p.win))
		if n == 0 {
			continue
		}
		var sx, su float64
		for _, o := range p.win {
			sx += o.x
			su += o.u
		}
		xm, um := sx/n, su/n
		c := um + bC*(now-xm)
		vc := p.s2/n + (now-xm)*(now-xm)*vbC
		res.Streams[k].Correction, res.Streams[k].CorrSigma = c, math.Sqrt(vc)
		corrV = append(corrV, est{c, vc + e.cfg.TimeFloor*e.cfg.TimeFloor, k})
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
	res.Correction, res.CorrSigma, rej = combine(corrV, e.cfg.RejectK)
	for _, i := range rej {
		res.Streams[i].Rejected = true
	}
	return res
}

// robustFit regresses u = a + b x, then drops points more than 4 robust
// sigmas (MAD-based) from the line and refits, so one miner with a badly
// set clock cannot drag a stream. Returns the inliers, slope, its variance
// and the residual variance.
func robustFit(win []obs) (inl []obs, b, vb, s2 float64, ok bool) {
	inl = win
	for iter := 0; iter < 3; iter++ {
		n := float64(len(inl))
		if n < 5 {
			return nil, 0, 0, 0, false
		}
		var sx, su float64
		for _, o := range inl {
			sx += o.x
			su += o.u
		}
		xm, um := sx/n, su/n
		var sxx, sxu float64
		for _, o := range inl {
			dx := o.x - xm
			sxx += dx * dx
			sxu += dx * (o.u - um)
		}
		if sxx <= 0 {
			return nil, 0, 0, 0, false
		}
		b = sxu / sxx
		res := make([]float64, len(inl))
		var rss float64
		for i, o := range inl {
			res[i] = o.u - um - b*(o.x-xm)
			rss += res[i] * res[i]
		}
		s2 = rss / (n - 2)
		vb = s2 / sxx
		abs := make([]float64, len(res))
		for i, r := range res {
			abs[i] = math.Abs(r)
		}
		sort.Float64s(abs)
		scale := math.Max(1.4826*abs[len(abs)/2], 0.5) // timestamps are whole seconds
		var keep []obs
		for i, o := range inl {
			if math.Abs(res[i]) <= 4*scale {
				keep = append(keep, o)
			}
		}
		if len(keep) == len(inl) {
			return inl, b, vb, s2, true
		}
		inl = keep
	}
	return inl, b, vb, s2, len(inl) >= 5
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
