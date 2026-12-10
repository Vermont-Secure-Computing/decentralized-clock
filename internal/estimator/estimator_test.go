package estimator

import (
	"math"
	"math/rand"
	"testing"
	"time"

	"github.com/Vermont-Secure-Computing/decentralized-clock/internal/chain"
)

// Synthetic chains, a local clock off by +40 ppm and +12 s, and one chain
// whose arrivals are delayed by an attacker. The estimator should recover
// the clock and reject the attacked chain.
func TestRecoversClockAndRejectsAttack(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	const y0, off0, days = 40e-6, 12.0, 1.0
	local := func(tt float64) float64 { return off0 + tt*(1+y0) }
	streams := []chain.Stream{
		{Name: "fast", TargetInterval: 13 * time.Second, RateSysSigma: 0.01},
		{Name: "mid", TargetInterval: 60 * time.Second, RateSysSigma: 0.01},
		{Name: "slow", TargetInterval: 120 * time.Second, RateSysSigma: 0.01},
		{Name: "attacked", TargetInterval: 75 * time.Second, RateSysSigma: 0.01},
	}
	sigma := map[string]float64{"fast": 1, "mid": 20, "slow": 30, "attacked": 20}
	e := New(DefaultConfig(days*86400), streams)
	for _, s := range streams {
		T := s.TargetInterval.Seconds()
		for tt := rng.ExpFloat64() * T; tt < days*86400; tt += rng.ExpFloat64() * T {
			delay := 0.3 * rng.ExpFloat64()
			if s.Name == "attacked" {
				delay += 300 * tt / (days * 86400) // ramp to 5 minutes
			}
			e.Add(s.Name, local(tt+delay), tt+rng.NormFloat64()*sigma[s.Name])
		}
	}
	now := local(days * 86400)
	r := e.Estimate(now)
	trueCorr := days*86400 - now
	if math.Abs(r.Correction-trueCorr) > 1.0 {
		t.Errorf("correction %.3f, want %.3f", r.Correction, trueCorr)
	}
	if math.Abs(r.StampY-y0) > 5e-6 {
		t.Errorf("stamp y %.2e, want %.2e", r.StampY, y0)
	}
	for _, s := range r.Streams {
		if s.Name == "attacked" && !s.Rejected {
			t.Errorf("attacked stream not rejected: %+v", s)
		}
		if s.Name != "attacked" && s.Rejected {
			t.Errorf("honest stream rejected: %+v", s)
		}
	}
}
