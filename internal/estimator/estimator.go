// Package estimator turns block observations into a clock.
//
//   - timestamp mode: a Kalman filter over [offset, frequency, per-stream
//     bias] (see kalman.go). PoW time is *defined* as the weighted consensus
//     of the chains (biases sum to zero), so no external reference is used.
//   - rate mode: fractional frequency error from block counts and target
//     intervals only, over a window. Trusts nobody's clock; a cross-check.
package estimator

import (
	"math"
	"sort"
	"sync"

	"github.com/Vermont-Secure-Computing/decentralized-clock/internal/chain"
)

type obs struct{ x, u float64 } // x = local reading, u = timestamp - x

type series struct {
	stream  chain.Stream
	idx     int
	obs     []obs   // recent observations, for rate mode and block counts
	r2      float64 // EWMA of squared innovations, to learn timestamp noise
	nInnov  int
	lastInn float64
	gated   int
	zEWMA   float64 // signed normalized innovation, smoothed: detects drift onset
	onset   float64 // local time the current drift began
}

// entry is one filter input, kept so history can be replayed.
type entry struct {
	c       int
	t, z, R float64
	seed    bool
}

type checkpoint struct {
	kf  *kalman
	pos int // index into entries of the first entry after the checkpoint
	t   float64
}

// Config tunes the estimator.
type Config struct {
	Window     float64 // rate-mode window and block-count window [s]
	RejectK    float64 // gate: reject a block whose innovation exceeds k sigma
	MinBlocks  int     // rate mode: minimum blocks in window
	Start      float64 // local reading when observation began
	FreqPrior  float64 // initial frequency uncertainty (fractional)
	OscWander  float64 // oscillator frequency random walk per sqrt(day)
	BiasWander float64 // stream bias random walk [s per sqrt(day)]
	TimeFloor  float64 // minimum timestamp noise per block [s]
}

func DefaultConfig(window float64) Config {
	return Config{Window: window, RejectK: 5, MinBlocks: 5, FreqPrior: 1e-4,
		OscWander: 2e-6, BiasWander: 1, TimeFloor: 0.5}
}

type Estimator struct {
	mu     sync.Mutex
	cfg    Config
	series map[string]*series
	names  []string
	kf     *kalman
	seeds  map[string]seed

	entries     []entry
	checkpoints []checkpoint
	nis         float64 // EWMA of (innovation/sigma)^2 over accepted blocks: ~1 when consistent
	nisN        int
}

type seed struct{ ts, local, T, sigma float64 }

func New(cfg Config, streams []chain.Stream) *Estimator {
	e := &Estimator{cfg: cfg, series: map[string]*series{}, seeds: map[string]seed{}}
	w := make([]float64, len(streams))
	for i, s := range streams {
		e.series[s.Name] = &series{stream: s, idx: i}
		e.names = append(e.names, s.Name)
		w[i] = s.Weight
		if w[i] == 0 {
			w[i] = 1
		}
	}
	e.kf = newKalman(len(streams), w, cfg.FreqPrior, cfg.OscWander, cfg.BiasWander)
	e.checkpoints = []checkpoint{{kf: e.kf.clone(), pos: 0, t: math.Inf(-1)}}
	return e
}

const checkpointEvery = 6 * 3600.0

// feed runs one entry through the filter, keeping the replay log, taking
// checkpoints, and rewinding if the entry pushed its stream into quarantine.
func (e *Estimator) feed(en entry, gate float64) (bool, float64, float64) {
	last := e.checkpoints[len(e.checkpoints)-1]
	if en.t-last.t >= checkpointEvery && e.kf.inited {
		e.checkpoints = append(e.checkpoints, checkpoint{kf: e.kf.clone(), pos: len(e.entries), t: en.t})
		if len(e.checkpoints) > 6 { // keep about 1.5 days of history
			drop := e.checkpoints[1].pos
			e.entries = append([]entry(nil), e.entries[drop:]...)
			e.checkpoints = e.checkpoints[1:]
			for i := range e.checkpoints {
				e.checkpoints[i].pos -= drop
			}
		}
	}
	e.entries = append(e.entries, en)
	wasQ := e.kf.quar[en.c] != nil
	ok, innov, sig := e.kf.measure(en.c, en.t, en.z, en.R, gate, en.seed)
	if !wasQ && e.kf.quar[en.c] != nil {
		e.rewind(en.c)
	}
	return ok, innov, sig
}

// rewind rebuilds the filter from the last checkpoint before stream c began
// drifting, replaying everything except c's data from the drift onset. An
// attacker who slowly ramps delays on one chain thus leaves no residue in
// the offset or frequency estimate once the chain is quarantined.
func (e *Estimator) rewind(c int) {
	var s *series
	for _, x := range e.series {
		if x.idx == c {
			s = x
		}
	}
	onset := s.onset
	ci := 0
	for i, cp := range e.checkpoints {
		if cp.t <= onset-60 {
			ci = i
		}
	}
	cp := e.checkpoints[ci]
	kf := cp.kf.clone()
	for _, en := range e.entries[cp.pos:] {
		if en.c == c && en.t >= onset {
			if kf.quar[c] == nil {
				kf.predict(en.t)
				kf.quar[c] = &quarantine{since: en.t, betaRef: kf.x[2+c], refVar: kf.measVar(c),
					b: en.z - kf.x[0], p: en.R + kf.P[0][0], hourMark: en.t, hourValue: en.z - kf.x[0]}
			}
			continue
		}
		kf.measure(en.c, en.t, en.z, en.R, e.cfg.RejectK, en.seed)
	}
	if kf.quar[c] == nil { // onset after all logged data: keep the live quarantine
		kf.quar[c] = e.kf.quar[c]
	}
	e.kf = kf
}

// noiseVar is the timestamp noise variance used for stream s: its prior
// until enough innovations are seen, then the learned value.
func (e *Estimator) noiseVar(s *series) float64 {
	sig := s.stream.TimestampSigma
	if sig <= 0 {
		sig = 30
	}
	v := sig * sig
	if s.nInnov >= 10 {
		// Learn downward freely, upward only to 2x the prior sigma: an
		// attacker ramping delays must not be able to widen the gate.
		v = math.Min(s.r2, 4*sig*sig)
	}
	return math.Max(v, e.cfg.TimeFloor*e.cfg.TimeFloor)
}

// Add records one live block observation. Observations should arrive in
// roughly increasing local time (they do, from the network).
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

	ok, innov, sig := e.feed(entry{c: s.idx, t: local, z: o.u, R: e.noiseVar(s)}, e.cfg.RejectK)
	// drift-onset tracking: the smoothed, signed normalized innovation stays
	// near zero for an honest stream; record when it last was.
	if !math.IsNaN(innov) && sig > 0 {
		prev := s.zEWMA
		s.zEWMA += (innov/sig - s.zEWMA) * 0.05
		// an honest stream's smoothed innovation keeps changing sign; a
		// drifting one goes one-sided. Onset = last sign change, less a margin.
		if prev == 0 || (prev > 0) != (s.zEWMA > 0) {
			s.onset = local - 600
		}
	}
	if ok && sig > 0 {
		z2 := innov * innov / (sig * sig)
		if e.nisN == 0 {
			e.nis = z2
		} else {
			e.nis += (z2 - e.nis) * 0.02
		}
		e.nisN++
	}
	if ok {
		// learn this stream's noise: innovation variance minus the filter's share
		R := e.noiseVar(s)
		hph := sig*sig - R
		// clip at 3 sigma so single large innovations don't inflate the estimate
		r := math.Max(math.Min(innov*innov, 9*sig*sig)-hph, 0)
		if s.nInnov == 0 {
			s.r2 = r
		} else {
			s.r2 += (r - s.r2) * 0.05
		}
		s.nInnov++
		s.lastInn = innov
	} else {
		s.gated++
	}
}

// Seed records a chain tip fetched at connect time. The newest block's age
// when we connect is exponential with mean T (memoryless), so the tip says
// true time at local reading x ~ ts + T, variance T^2 + sigma_ts^2.
func (e *Estimator) Seed(stream string, local, ts, T, tsSigma float64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	s := e.series[stream]
	if s == nil {
		return
	}
	if old, ok := e.seeds[stream]; ok && old.ts >= ts {
		return // one seed per stream: the first tip seen
	}
	e.seeds[stream] = seed{ts: ts, local: local, T: T, sigma: tsSigma}
	e.feed(entry{c: s.idx, t: local, z: ts + T - local, R: T*T + tsSigma*tsSigma, seed: true}, 0)
}

// StreamResult is one stream's state.
type StreamResult struct {
	Name       string
	Blocks     int     // in the window
	RateY      float64 // rate-mode fractional frequency error (NaN if too few blocks)
	RateSigma  float64
	Bias       float64 // beta: this stream's offset from the ensemble [s]
	BiasSigma  float64
	Noise      float64 // timestamp noise in use [s]
	Correction float64 // this stream's own view: theta + beta [s]
	CorrSigma  float64
	Gated      int  // blocks rejected by the innovation gate
	Rejected   bool // quarantined: excluded from the ensemble
	Seed       bool // display row for a boot-time tip seed
	StampY     float64
	StampSigma float64
}

// Result is the ensemble estimate.
type Result struct {
	Now        float64
	RateY      float64
	RateSigma  float64
	StampY     float64 // oscillator frequency error from the filter
	StampSigma float64
	Correction float64 // add to the local reading to get PoW time
	CorrSigma  float64
	SeedOnly   bool // only boot-time tip seeds so far
	Streams    []StreamResult

	Status      string  // "waiting", "seeded", "acquiring", "converging", "locked"
	Consistency float64 // RMS normalized innovation (~1 = chains agree as well as their error bars say)
	Healthy     int     // streams contributing to the consensus
	Quarantined int
	BlocksHour  int // blocks received in the last hour, all streams
}

func (e *Estimator) Estimate(now float64) Result {
	e.mu.Lock()
	defer e.mu.Unlock()
	x0 := math.Max(now-e.cfg.Window, e.cfg.Start)
	W := now - x0
	res := Result{Now: now, RateY: math.NaN(), StampY: math.NaN(), Correction: math.NaN()}
	k := e.kf
	theta, vt, meanBias := k.defined(now)
	have := k.live > 0 || len(e.seeds) > 0
	if have {
		res.Correction, res.CorrSigma = theta, math.Sqrt(vt)
		res.SeedOnly = k.live == 0
	}
	if k.live > 0 {
		res.StampY, res.StampSigma = 1/(1+k.x[1])-1, math.Sqrt(k.P[1][1])
	}
	var rateV []est
	for _, name := range e.names {
		s := e.series[name]
		cut := sort.Search(len(s.obs), func(i int) bool { return s.obs[i].x >= now-2*e.cfg.Window })
		s.obs = s.obs[cut:]
		i := sort.Search(len(s.obs), func(i int) bool { return s.obs[i].x >= x0 })
		n := len(s.obs) - i
		c := 2 + s.idx
		sr := StreamResult{Name: name, Blocks: n, RateY: math.NaN(), Correction: math.NaN(), Bias: math.NaN(),
			StampY: math.NaN(), Gated: s.gated, Rejected: k.quar[s.idx] != nil, Noise: math.Sqrt(e.noiseVar(s))}
		if n >= e.cfg.MinBlocks && W > 0 {
			T := s.stream.TargetInterval.Seconds()
			sr.RateY = W/(float64(n)*T) - 1
			sys := s.stream.RateSysSigma
			sr.RateSigma = math.Sqrt(1/float64(n) + sys*sys)
			rateV = append(rateV, est{sr.RateY, sr.RateSigma * sr.RateSigma, 0})
		}
		if s.nInnov > 0 || e.seeds[name].T > 0 {
			// bias relative to the consensus (the filter's own beta has an
			// arbitrary common mode)
			sr.Bias, sr.BiasSigma = k.x[c]-meanBias, math.Sqrt(k.relBiasVar(s.idx))
			if q := k.quar[s.idx]; q != nil {
				sr.Bias, sr.BiasSigma = q.b-meanBias, math.Sqrt(q.p)
			}
			sr.Correction = theta + sr.Bias
			sr.CorrSigma = math.Sqrt(vt + sr.BiasSigma*sr.BiasSigma)
		}
		res.Streams = append(res.Streams, sr)
	}
	for _, name := range e.names {
		if sd, ok := e.seeds[name]; ok {
			res.Streams = append(res.Streams, StreamResult{Name: name + " (tip seed)", RateY: math.NaN(), Bias: math.NaN(),
				StampY: math.NaN(), Correction: sd.ts + sd.T - sd.local, CorrSigma: math.Sqrt(sd.T*sd.T + sd.sigma*sd.sigma), Seed: true})
		}
	}
	res.RateY, res.RateSigma, _ = combine(rateV, e.cfg.RejectK)
	for _, name := range e.names {
		s := e.series[name]
		if k.quar[s.idx] != nil {
			res.Quarantined++
		} else if s.nInnov > 0 {
			res.Healthy++
		}
		i := sort.Search(len(s.obs), func(i int) bool { return s.obs[i].x >= now-3600 })
		res.BlocksHour += len(s.obs) - i
	}
	res.Consistency = math.NaN()
	if e.nisN >= 10 {
		res.Consistency = math.Sqrt(e.nis)
	}
	switch {
	case !have:
		res.Status = "waiting"
	case res.SeedOnly:
		res.Status = "seeded"
	case res.CorrSigma > 5:
		res.Status = "acquiring"
	case res.CorrSigma > 1:
		res.Status = "converging"
	default:
		res.Status = "locked"
	}
	return res
}

type est struct {
	v, variance float64
	idx         int
}

// combine: inverse-variance mean with iterative k-sigma rejection (rate mode).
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
