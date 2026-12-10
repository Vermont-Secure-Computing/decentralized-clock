package estimator

import "math"

// kalman is the clock's ensemble filter.
//
// State, all relative to the local oscillator reading x:
//
//	x[0] = theta   offset: PoW time - local reading [s]
//	x[1] = b       d(theta)/dx: the oscillator's frequency error (y ~ -b)
//	x[2+c] = beta_c  stream c's bias: how far its timestamps-minus-arrivals
//	               sit from the ensemble (template age, propagation, pool habits)
//
// A block on stream c measures  z = ts - x_arrival = theta + beta_c + noise.
//
// PoW time is *defined* at output as theta plus the weighted mean bias of the
// healthy streams, i.e. the weighted consensus of the chains, the way TAI is
// defined by its clock ensemble. No external reference enters anywhere.
type kalman struct {
	n      int
	x      []float64
	P      [][]float64
	t      float64 // local reading the state refers to
	inited bool

	qb    float64 // frequency random walk, variance per second
	qBeta float64 // bias random walk, variance per second
	w     []float64

	quar []*quarantine // per stream; nil when healthy
	fail []int         // consecutive gated measurements
	live int           // accepted live measurements so far
}

// quarantine tracks a stream that stopped agreeing with the ensemble. Its
// bias is followed by a separate scalar filter so it cannot pull theta, and
// it rejoins when it returns to its pre-quarantine bias (a transient), or
// after a long stable period at a new bias (a genuine change, e.g. pools).
type quarantine struct {
	since     float64
	betaRef   float64 // main-filter bias when quarantined
	refVar    float64 // variance of theta+beta then; huge if the stream never established a bias
	b, p      float64 // scalar filter on the stream's bias
	pass      int
	hourMark  float64
	hourValue float64
	stable    bool
}

func newKalman(m int, w []float64, freqPrior, oscWanderPerSqrtDay, biasWanderPerSqrtDay float64) *kalman {
	n := 2 + m
	k := &kalman{n: n, x: make([]float64, n), P: make([][]float64, n), w: w,
		quar: make([]*quarantine, m), fail: make([]int, m)}
	for i := range k.P {
		k.P[i] = make([]float64, n)
	}
	k.P[0][0] = 1e12                  // offset: unknown
	k.P[1][1] = freqPrior * freqPrior // frequency: within prior
	for c := 0; c < m; c++ {
		k.P[2+c][2+c] = 60 * 60 // biases: tens of seconds
	}
	k.qb = oscWanderPerSqrtDay * oscWanderPerSqrtDay / 86400
	k.qBeta = biasWanderPerSqrtDay * biasWanderPerSqrtDay / 86400
	return k
}

// predict advances the state to local reading t.
func (k *kalman) predict(t float64) {
	if !k.inited {
		k.t, k.inited = t, true
		return
	}
	dt := t - k.t
	if dt <= 0 {
		return // slightly out-of-order arrivals: treat as simultaneous
	}
	k.t = t
	k.x[0] += k.x[1] * dt
	// P = F P F^T with F = I + dt*E01
	for i := 0; i < k.n; i++ {
		k.P[0][i] += dt * k.P[1][i]
	}
	for i := 0; i < k.n; i++ {
		k.P[i][0] += dt * k.P[i][1]
	}
	k.P[0][0] += k.qb * dt * dt * dt / 3
	k.P[0][1] += k.qb * dt * dt / 2
	k.P[1][0] += k.qb * dt * dt / 2
	k.P[1][1] += k.qb * dt
	for c := 2; c < k.n; c++ {
		k.P[c][c] += k.qBeta * dt
	}
}

// update applies z = h.x + noise(R). With gate>0, rejects if the innovation
// exceeds gate*sqrt(S). Returns innovation, its sigma, and whether accepted.
func (k *kalman) update(h []float64, z, R, gate float64) (float64, float64, bool) {
	ph := make([]float64, k.n)
	var hx, S float64
	for i := 0; i < k.n; i++ {
		if h[i] == 0 {
			continue
		}
		hx += h[i] * k.x[i]
		for j := 0; j < k.n; j++ {
			ph[j] += k.P[j][i] * h[i]
		}
	}
	for i := 0; i < k.n; i++ {
		S += h[i] * ph[i]
	}
	S += R
	innov := z - hx
	if gate > 0 && innov*innov > gate*gate*S {
		return innov, math.Sqrt(S), false
	}
	for i := 0; i < k.n; i++ {
		k.x[i] += ph[i] / S * innov
	}
	for i := 0; i < k.n; i++ {
		for j := 0; j < k.n; j++ {
			k.P[i][j] -= ph[i] * ph[j] / S
		}
	}
	for i := 0; i < k.n; i++ { // keep symmetric
		for j := i + 1; j < k.n; j++ {
			m := (k.P[i][j] + k.P[j][i]) / 2
			k.P[i][j], k.P[j][i] = m, m
		}
	}
	return innov, math.Sqrt(S), true
}

// The common mode of theta and the biases is unobservable (a block measures
// only theta + beta_c); the biases' priors give it a loose gauge, and the
// *definition* of PoW time is applied at output, see defined(). No
// constraint is imposed inside the filter, so changing which streams are
// healthy never conflicts with earlier information.

// measure feeds one block observation of stream c at local reading t.
// seed=true marks a boot-time tip estimate: never gated, never quarantines.
func (k *kalman) measure(c int, t, z, R, gate float64, seed bool) (accepted bool, innov, sigma float64) {
	k.predict(t)
	if q := k.quar[c]; q != nil && !seed {
		return k.measureQuarantined(c, q, t, z, R, gate), math.NaN(), math.NaN()
	}
	h := make([]float64, k.n)
	h[0], h[2+c] = 1, 1
	g := gate
	if seed || k.live < 3 {
		g = 0 // nothing to gate against yet
	}
	innov, sigma, ok := k.update(h, z, R, g)
	if ok {
		k.fail[c] = 0
		if !seed {
			k.live++
		}
		return true, innov, sigma
	}
	k.fail[c]++
	if k.fail[c] >= 3 {
		k.quar[c] = &quarantine{since: t, betaRef: k.x[2+c], refVar: k.measVar(c),
			b: z - k.x[0], p: R + k.P[0][0], hourMark: t, hourValue: z - k.x[0]}
	}
	return false, innov, sigma
}

func (k *kalman) measureQuarantined(c int, q *quarantine, t, z, R, gate float64) bool {
	// scalar filter on this stream's bias, theta taken as known
	q.p += k.qBeta * 10 * math.Max(t-q.hourMark, 0) / 3600 // allow faster drift while quarantined
	obs := z - k.x[0]
	S := q.p + R + k.P[0][0]
	K := q.p / S
	q.b += K * (obs - q.b)
	q.p *= 1 - K
	if t-q.hourMark >= 3600 {
		q.stable = math.Abs(q.b-q.hourValue) < 1.0
		q.hourMark, q.hourValue = t, q.b
	}
	// rejoin when back near the pre-quarantine bias (a transient attack or
	// outage), or after 24 h stable at a new bias (a genuine change)
	// compare the full measurement with what the stream predicted before it
	// drifted: theta (now) + its pre-quarantine bias
	tol := math.Max(3*math.Sqrt(q.refVar+R), 2)
	established := q.refVar < 60*60
	if established && math.Abs(z-(k.x[0]+q.betaRef)) < tol {
		q.pass++
	} else {
		q.pass = 0
	}
	switch {
	case q.pass >= 20:
		k.quar[c], k.fail[c] = nil, 0
	case t-q.since > 86400 && q.stable:
		k.x[2+c] = q.b
		for i := 0; i < k.n; i++ {
			k.P[2+c][i], k.P[i][2+c] = 0, 0
		}
		k.P[2+c][2+c] = q.p + 4
		k.quar[c], k.fail[c] = nil, 0
	}
	return false
}

// defined returns the PoW-time offset at local reading t:
//
//	theta + sum_c w_c beta_c / sum_c w_c   over healthy streams
//
// i.e. the weighted consensus of the chains (as TAI is of its clocks), and
// its variance; plus the ensemble mean bias, to report per-stream biases
// relative to the consensus.
func (k *kalman) defined(t float64) (off, v, meanBias float64) {
	dt := t - k.t
	if dt < 0 {
		dt = 0
	}
	h := make([]float64, k.n)
	h[0], h[1] = 1, dt
	var W float64
	for c, w := range k.w {
		if k.quar[c] == nil && w > 0 {
			W += w
		}
	}
	for c, w := range k.w {
		if k.quar[c] == nil && w > 0 && W > 0 {
			h[2+c] = w / W
			meanBias += w / W * k.x[2+c]
		}
	}
	for i := 0; i < k.n; i++ {
		off += h[i] * k.x[i]
		for j := 0; j < k.n; j++ {
			v += h[i] * k.P[i][j] * h[j]
		}
	}
	v += k.qb * dt * dt * dt / 3
	return
}

// measVar is the variance of theta + beta_c, the quantity a block measures
// (the biases alone carry the unobservable common-mode uncertainty).
func (k *kalman) measVar(c int) float64 {
	i := 2 + c
	return k.P[0][0] + 2*k.P[0][i] + k.P[i][i]
}

// relBiasVar is the variance of beta_c relative to the weighted consensus of
// healthy streams, the uncertainty of the bias as reported.
func (k *kalman) relBiasVar(c int) float64 {
	h := make([]float64, k.n)
	var W float64
	for j, w := range k.w {
		if k.quar[j] == nil && w > 0 {
			W += w
		}
	}
	for j, w := range k.w {
		if k.quar[j] == nil && w > 0 && W > 0 {
			h[2+j] -= w / W
		}
	}
	h[2+c] += 1
	var v float64
	for i := 0; i < k.n; i++ {
		for j := 0; j < k.n; j++ {
			v += h[i] * k.P[i][j] * h[j]
		}
	}
	return math.Max(v, 0)
}

// clone deep-copies the filter (for checkpoints and replay).
func (k *kalman) clone() *kalman {
	c := *k
	c.x = append([]float64(nil), k.x...)
	c.P = make([][]float64, k.n)
	for i := range k.P {
		c.P[i] = append([]float64(nil), k.P[i]...)
	}
	c.w = append([]float64(nil), k.w...)
	c.fail = append([]int(nil), k.fail...)
	c.quar = make([]*quarantine, len(k.quar))
	for i, q := range k.quar {
		if q != nil {
			qq := *q
			c.quar[i] = &qq
		}
	}
	return &c
}
