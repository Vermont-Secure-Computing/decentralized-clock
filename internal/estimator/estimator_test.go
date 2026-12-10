package estimator

import (
	"math"
	"math/rand"
	"sort"
	"testing"
	"time"

	"github.com/Vermont-Secure-Computing/decentralized-clock/internal/chain"
)

type ev struct {
	stream    string
	local, ts float64
}

// gen makes time-ordered observations for streams with given intervals,
// timestamp noise and constant biases; local clock = off0 + t(1+y0).
func gen(rng *rand.Rand, dur, off0, y0 float64, spec map[string][3]float64, extra func(name string, t float64) float64) []ev {
	var out []ev
	for name, p := range spec {
		T, sig, bias := p[0], p[1], p[2]
		for t := rng.ExpFloat64() * T; t < dur; t += rng.ExpFloat64() * T {
			delay := 0.3 * rng.ExpFloat64()
			if extra != nil {
				delay += extra(name, t)
			}
			arr := t + delay
			out = append(out, ev{name, off0 + arr*(1+y0), t + bias + rng.NormFloat64()*sig})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].local < out[j].local })
	return out
}

func streamsOf(spec map[string][3]float64) []chain.Stream {
	var ss []chain.Stream
	for name, p := range spec {
		ss = append(ss, chain.Stream{Name: name, TargetInterval: time.Duration(p[0] * float64(time.Second)),
			RateSysSigma: 0.01, TimestampSigma: p[1]})
	}
	sort.Slice(ss, func(i, j int) bool { return ss[i].Name < ss[j].Name })
	return ss
}

func find(r Result, name string) StreamResult {
	for _, s := range r.Streams {
		if s.Name == name {
			return s
		}
	}
	return StreamResult{}
}

// Recover offset and frequency with per-chain biases, and quarantine a
// chain whose arrivals an attacker delays more and more.
func TestRecoversClockAndQuarantinesAttack(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	const y0, off0, dur = 40e-6, 12.0, 86400.0
	spec := map[string][3]float64{ // T, sigma_ts, bias
		"fast": {15, 5, +3}, "mid": {60, 20, -25}, "slow": {120, 30, +10}, "attacked": {75, 10, +12},
	}
	evs := gen(rng, dur, off0, y0, spec, func(name string, t float64) float64 {
		if name == "attacked" && t > dur/2 {
			return 300 * (t - dur/2) / (dur / 2) // ramp to 5 minutes
		}
		return 0
	})
	e := New(DefaultConfig(3600), streamsOf(spec))
	for _, v := range evs {
		e.Add(v.stream, v.local, v.ts)
	}
	now := off0 + dur*(1+y0)
	r := e.Estimate(now)
	// PoW time is the consensus: true time + weighted mean bias of healthy
	// chains (equal weights) minus mean delay. Expect within a few seconds of
	// true + mean(+3,-25,+10) ~ true - 4.
	want := dur - now + (3-25+10)/3.0
	if math.Abs(r.Correction-want) > 3 {
		t.Errorf("correction %.2f, want ~%.2f (±%.2f)", r.Correction, want, r.CorrSigma)
	}
	if math.Abs(r.StampY-y0) > 3*r.StampSigma {
		t.Errorf("freq %.2e want %.2e", r.StampY, y0)
	}
	if !find(r, "attacked").Rejected {
		t.Errorf("attacked stream not quarantined: %+v", find(r, "attacked"))
	}
	for _, n := range []string{"fast", "mid", "slow"} {
		if find(r, n).Rejected {
			t.Errorf("%s quarantined", n)
		}
	}
	// relative biases recovered: mid - fast ~ -28
	if d := find(r, "mid").Bias - find(r, "fast").Bias; math.Abs(d-(-28)) > 4 {
		t.Errorf("relative bias mid-fast %.1f, want -28", d)
	}
}

func TestSeedOnlyThenLive(t *testing.T) {
	spec := map[string][3]float64{"a": {15, 5, 0}, "b": {60, 20, 0}}
	e := New(DefaultConfig(3600), streamsOf(spec))
	const off = 7.0
	rng := rand.New(rand.NewSource(3))
	e.Seed("a", 1000-off, 1000-rng.ExpFloat64()*15, 15, 5)
	e.Seed("b", 1000-off, 1000-rng.ExpFloat64()*60, 60, 20)
	r := e.Estimate(1000 - off)
	if !r.SeedOnly || math.Abs(r.Correction-off) > 3*r.CorrSigma+5 || r.CorrSigma > 30 {
		t.Fatalf("seeded: %.1f ± %.1f (seedOnly=%v), want %.1f", r.Correction, r.CorrSigma, r.SeedOnly, off)
	}
	for _, v := range gen(rng, 3600, -off, 0, spec, nil) {
		e.Add(v.stream, v.local+1000, v.ts+1000)
	}
	r = e.Estimate(4600 - off)
	if r.SeedOnly || math.Abs(r.Correction-off) > 2 {
		t.Fatalf("live: %.2f ± %.2f, want %.1f", r.Correction, r.CorrSigma, off)
	}
}

// One wild timestamp is gated; a single block on a slow chain still gets a bias.
func TestOutlierGatedAndSingleBlock(t *testing.T) {
	rng := rand.New(rand.NewSource(5))
	spec := map[string][3]float64{"fast": {15, 5, 0}, "slow": {600, 90, 0}}
	evs := gen(rng, 3600, -485, 0, map[string][3]float64{"fast": spec["fast"]}, nil)
	evs[100].ts += 250
	e := New(DefaultConfig(3600), streamsOf(spec))
	for i, v := range evs {
		e.Add(v.stream, v.local, v.ts)
		if i == len(evs)/2 {
			e.Add("slow", v.local, v.local+485+10)
		}
	}
	r := e.Estimate(3600 - 485)
	if f := find(r, "fast"); f.Gated < 1 || f.Rejected {
		t.Fatalf("outlier not gated (or stream quarantined): %+v", f)
	}
	if s := find(r, "slow"); math.IsNaN(s.Bias) {
		t.Fatalf("single-block stream has no bias: %+v", s)
	}
	if math.Abs(r.Correction-485) > 2 {
		t.Fatalf("correction %.2f", r.Correction)
	}
}
