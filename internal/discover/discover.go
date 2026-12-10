// Package discover helps a user build a peer list. It is a one-off, opt-in
// tool: resolve the chain's DNS seeds (and any extra candidates), handshake
// with each, flag outliers, and print a peer list to review and paste into
// the config. The running clock never uses DNS seeds.
package discover

import (
	"context"
	"fmt"
	"io"
	"math/rand"
	"net"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Vermont-Secure-Computing/decentralized-clock/internal/chain"
)

type Options struct {
	MaxProbe int      // max candidates to probe
	Pick     int      // peers to suggest
	Extra    []string // extra candidate addresses
}

type result struct {
	chain.PeerInfo
	err   error
	flags []string
}

func Run(ctx context.Context, spec chain.Spec, prober chain.Prober, opt Options, w io.Writer) error {
	cands := append([]string{}, opt.Extra...)
	fixed, _ := spec.Params["seed_nodes"].([]any)
	for _, a := range fixed {
		if s, ok := a.(string); ok {
			cands = append(cands, s)
		}
	}
	if len(fixed) > 0 {
		fmt.Fprintf(w, "# %d fixed seed nodes\n", len(fixed))
	}
	seeds, _ := spec.Params["dns_seeds"].([]any)
	for _, s := range seeds {
		host, _ := s.(string)
		lctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		ips, err := net.DefaultResolver.LookupHost(lctx, host)
		cancel()
		if err != nil {
			fmt.Fprintf(w, "# seed %s: %v\n", host, err)
			continue
		}
		fmt.Fprintf(w, "# seed %s: %d addresses\n", host, len(ips))
		cands = append(cands, ips...)
	}
	cands = dedupe(cands)
	rand.Shuffle(len(cands), func(i, j int) { cands[i], cands[j] = cands[j], cands[i] })
	if len(cands) > opt.MaxProbe {
		cands = cands[:opt.MaxProbe]
	}
	if len(cands) == 0 {
		return fmt.Errorf("no candidates: no seeds resolved and none given")
	}
	fmt.Fprintf(w, "# probing %d candidates...\n", len(cands))

	results := make([]result, len(cands))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 16)
	for i, a := range cands {
		wg.Add(1)
		go func(i int, a string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			pctx, cancel := context.WithTimeout(ctx, 15*time.Second)
			defer cancel()
			info, err := prober.Probe(pctx, a)
			if info.Addr == "" {
				info.Addr = a
			}
			results[i] = result{PeerInfo: info, err: err}
		}(i, a)
	}
	wg.Wait()

	flagOutliers(results, spec)
	sort.Slice(results, func(i, j int) bool {
		if (results[i].err == nil) != (results[j].err == nil) {
			return results[i].err == nil
		}
		return results[i].RTT < results[j].RTT
	})

	fmt.Fprintf(w, "#\n# %-40s %8s %10s %9s  %s\n", "address", "rtt", "height", "protocol", "user agent / notes")
	for _, r := range results {
		if r.err != nil {
			fmt.Fprintf(w, "# %-40s unreachable: %v\n", r.Addr, short(r.err))
			continue
		}
		note := r.UserAgent
		if len(r.flags) > 0 {
			note += "  !! " + strings.Join(r.flags, ", ")
		}
		fmt.Fprintf(w, "# %-40s %8s %10d %9d  %s\n", r.Addr, r.RTT.Round(time.Millisecond), r.Height, r.Protocol, note)
	}

	picked := pick(results, opt.Pick)
	fmt.Fprintf(w, "\n# Suggested peers for %s: fastest responders, at most one per /16 network.\n", spec.Name)
	fmt.Fprintf(w, "# Review before use. Adding a node you or a friend run is worth more than any list.\n")
	quoted := make([]string, len(picked))
	for i, p := range picked {
		quoted[i] = fmt.Sprintf("%q", p)
	}
	fmt.Fprintf(w, "[[chain]]\npreset = %q\npeers = [%s]\n", spec.Name, strings.Join(quoted, ", "))
	return nil
}

// flagOutliers marks peers whose height disagrees with the median, or whose
// user agent matches a known-bad pattern for this chain.
func flagOutliers(rs []result, spec chain.Spec) {
	var hs []int64
	for _, r := range rs {
		if r.err == nil && r.Height > 0 {
			hs = append(hs, r.Height)
		}
	}
	var med int64
	if len(hs) > 0 {
		sort.Slice(hs, func(i, j int) bool { return hs[i] < hs[j] })
		med = hs[len(hs)/2]
	}
	tol := int64(6)
	if T := spec.TargetInterval.Seconds(); T > 0 && int64(3600/T) > tol {
		tol = int64(3600 / T) // about an hour of blocks
	}
	bad, _ := spec.Params["suspect_user_agents"].([]any)
	for i := range rs {
		r := &rs[i]
		if r.err != nil {
			continue
		}
		if med > 0 && r.Height > 0 && abs(r.Height-med) > tol {
			r.flags = append(r.flags, fmt.Sprintf("height %+d from median", r.Height-med))
		}
		for _, b := range bad {
			if s, _ := b.(string); s != "" && strings.Contains(r.UserAgent, s) {
				r.flags = append(r.flags, "suspect user agent")
			}
		}
	}
}

func pick(rs []result, n int) []string {
	seen := map[string]bool{}
	var out []string
	for _, r := range rs {
		if len(out) >= n {
			break
		}
		if r.err != nil || len(r.flags) > 0 {
			continue
		}
		net16 := prefix16(r.Addr)
		if seen[net16] {
			continue
		}
		seen[net16] = true
		out = append(out, r.Addr)
	}
	return out
}

func prefix16(addr string) string {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return host
	}
	if v4 := ip.To4(); v4 != nil {
		return fmt.Sprintf("%d.%d", v4[0], v4[1])
	}
	return ip.Mask(net.CIDRMask(32, 128)).String() // IPv6: group by /32
}

func dedupe(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func abs(x int64) int64 {
	if x < 0 {
		return -x
	}
	return x
}

func short(err error) string {
	s := err.Error()
	if len(s) > 60 {
		s = s[:60] + "..."
	}
	return s
}
