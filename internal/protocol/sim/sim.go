// Package sim is a synthetic protocol: Poisson blocks with noisy timestamps
// announced by fake peers with random latency. For demos and for exercising
// the GUI and estimator without network access. Also the smallest complete
// example of a protocol plug-in.
//
// Params: clock_offset [s] (how far header time sits from the local clock),
// timestamp_sigma [s], latency [s] (mean extra per-peer delay).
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
	return &client{spec: spec, now: now,
		offset:  num(spec.Params, "clock_offset", 0),
		tsSigma: num(spec.Params, "timestamp_sigma", 1),
		latency: num(spec.Params, "latency", 0.3)}, nil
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
			go func(p string, delay float64) {
				time.Sleep(time.Duration(delay * float64(time.Second)))
				status.Touch(c.spec.Name, p)
				out <- chain.Announcement{Chain: c.spec.Name, Peer: p, Hash: h.Hash, Header: h, Local: c.now()}
			}(p, delay)
		}
	}
}
