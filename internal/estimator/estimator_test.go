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

// With only tip seeds, the clock should land within the expected spread;
// once live data arrives, seeds should no longer matter.
func TestSeedOnlyThenLive(t *testing.T) {
	streams := []chain.Stream{{Name: "fast", TargetInterval: 15 * time.Second, RateSysSigma: 0.01}}
	cfg := DefaultConfig(3600)
	e := New(cfg, streams)
	const off = 7.0 // true = local + off
	rng := rand.New(rand.NewSource(3))
	// tips: true now = 1000; tip mined age ~Exp(T) ago
	for _, c := range []struct {
		name string
		T    float64
	}{{"a", 15}, {"b", 60}, {"c", 75}, {"d", 120}} {
		age := rng.ExpFloat64() * c.T
		e.Seed(c.name, 1000-off, 1000-age, c.T, 2)
	}
	r := e.Estimate(1000 - off)
	if !r.SeedOnly {
		t.Fatal("expected seed-only estimate")
	}
	if math.Abs(r.Correction-off) > 3*r.CorrSigma || r.CorrSigma > 20 {
		t.Fatalf("seeded correction %.1f ± %.1f, want %.1f", r.Correction, r.CorrSigma, off)
	}
	for tt := 1000.0; tt < 4600; tt += rng.ExpFloat64() * 15 {
		e.Add("fast", tt-off+0.2, tt+rng.NormFloat64())
	}
	r = e.Estimate(4600 - off)
	if r.SeedOnly || math.Abs(r.Correction-off) > 1 {
		t.Fatalf("live correction %.2f (seedOnly=%v), want %.1f", r.Correction, r.SeedOnly, off)
	}
}

// A stream with a single block still contributes an offset (via the
// shared slope), and one wild timestamp doesn't drag a fitted stream.
func TestSingleBlockAndOutlier(t *testing.T) {
	streams := []chain.Stream{
		{Name: "fast", TargetInterval: 15 * time.Second, RateSysSigma: 0.01, TimestampSigma: 5},
		{Name: "slow", TargetInterval: 600 * time.Second, RateSysSigma: 0.02, TimestampSigma: 90},
	}
	e := New(DefaultConfig(3600), streams)
	const off = -485.0 // local clock 485 s fast
	rng := rand.New(rand.NewSource(5))
	k := 0
	for tt := 0.0; tt < 3600; tt += rng.ExpFloat64() * 15 {
		ts := tt + rng.NormFloat64()*5
		if k == 20 {
			ts += 250 // one miner with a skewed clock
		}
		k++
		e.Add("fast", tt-off+0.3, ts)
	}
	e.Add("slow", 1800-off+0.3, 1800+10)
	r := e.Estimate(3600 - off)
	var slow, fast StreamResult
	for _, s := range r.Streams {
		switch s.Name {
		case "slow":
			slow = s
		case "fast":
			fast = s
		}
	}
	if math.IsNaN(slow.Correction) || math.Abs(slow.Correction-off) > 3*slow.CorrSigma {
		t.Fatalf("single-block stream: %+v", slow)
	}
	if math.Abs(fast.Correction-off) > 2 {
		t.Fatalf("outlier dragged fast stream: %+v", fast)
	}
}
