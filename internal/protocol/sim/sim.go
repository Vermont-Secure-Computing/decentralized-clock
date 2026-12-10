// Package sim is a synthetic protocol: Poisson blocks with noisy timestamps
// announced by fake peers with random latency. For demos and for exercising
// the GUI and estimator without network access. Also the smallest complete
// example of a protocol plug-in.
//
// Params: clock_offset [s] (how far header time sits from the local clock;
// a per-chain difference is a bias), latency [s] (mean extra per-peer delay),
// attack_after [s] and attack_delay_per_min [s/min] (an eclipse attacker
// delaying all peers more and more). timestamp_sigma is the chain field.
package sim

import (
	"context"
	"fmt"
	"math/rand"
	"time"

	"github.com/Vermont-Secure-Computing/decentralized-clock/internal/chain"
	"github.com/Vermont-Secure-Computing/decentralized-clock/internal/status"
)

func init() { chain.Register("sim", newClient) }

type client struct {
	spec                     chain.Spec
	now                      func() float64
	offset, tsSigma, latency float64
	rampAfter, rampPerMin    float64 // attack: delay grows by rampPerMin s/min after rampAfter s
	start                    float64
}

func num(m map[string]any, k string, def float64) float64 {
	switch v := m[k].(type) {
	case int64:
		return float64(v)
	case float64:
		return v
	}
	return def
}

func newClient(spec chain.Spec, now func() float64) (chain.Client, error) {
	if spec.TimestampSigma <= 0 {
		spec.TimestampSigma = 1
	}
	return &client{spec: spec, now: now,
		offset:     num(spec.Params, "clock_offset", 0),
		tsSigma:    spec.TimestampSigma,
		latency:    num(spec.Params, "latency", 0.3),
		rampAfter:  num(spec.Params, "attack_after", -1),
		rampPerMin: num(spec.Params, "attack_delay_per_min", 0),
		start:      now()}, nil
}

func (c *client) Run(ctx context.Context, out chan<- chain.Announcement) {
	rng := rand.New(rand.NewSource(time.Now().UnixNano()))
	for _, p := range c.spec.Peers {
		status.Connected(c.spec.Name, p, "simulated peer", 0)
	}
	T := c.spec.TargetInterval.Seconds()
	height := int64(1000)
	// Like a real catch-up: report the current tip, whose age is Exp(T).
	if len(c.spec.Peers) > 0 {
		tipTS := c.now() + c.offset - rng.ExpFloat64()*T
		h := &chain.Header{Hash: fmt.Sprintf("tip%016x", rng.Uint64()), Timestamp: time.Unix(0, int64(tipTS*1e9))}
		out <- chain.Announcement{Chain: c.spec.Name, Peer: c.spec.Peers[0], Hash: h.Hash, Header: h, Local: c.now(), Seed: true}
	}
	for {
		wait := time.Duration(rng.ExpFloat64() * T * float64(time.Second))
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		height++
		mined := c.now()
		h := &chain.Header{
			Hash:      fmt.Sprintf("%016x%016x", rng.Uint64(), rng.Uint64()),
			Timestamp: time.Unix(0, int64((mined+c.offset+rng.NormFloat64()*c.tsSigma)*1e9)),
		}
		for i, p := range c.spec.Peers {
			delay := (0.05 + float64(i)*0.1 + rng.ExpFloat64()*c.latency)
			if el := mined - c.start; c.rampAfter >= 0 && el > c.rampAfter {
				delay += c.rampPerMin * (el - c.rampAfter) / 60 // an attacker delaying every peer, more and more
			}
			go func(p string, delay float64) {
				time.Sleep(time.Duration(delay * float64(time.Second)))
				status.Touch(c.spec.Name, p)
				out <- chain.Announcement{Chain: c.spec.Name, Peer: p, Hash: h.Hash, Header: h, Local: c.now()}
			}(p, delay)
		}
	}
}
