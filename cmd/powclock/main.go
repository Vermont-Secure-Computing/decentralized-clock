// powclock: a clock disciplined by proof-of-work networks.
package main

import (
	"context"
	"encoding/csv"
	"flag"
	"fmt"
	"log"
	"math"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Vermont-Secure-Computing/decentralized-clock/internal/arrivals"
	"github.com/Vermont-Secure-Computing/decentralized-clock/internal/chain"
	"github.com/Vermont-Secure-Computing/decentralized-clock/internal/config"
	"github.com/Vermont-Secure-Computing/decentralized-clock/internal/estimator"
	"github.com/Vermont-Secure-Computing/decentralized-clock/internal/gui"
	"github.com/Vermont-Secure-Computing/decentralized-clock/internal/localclock"
	"github.com/Vermont-Secure-Computing/decentralized-clock/internal/peers"
	"github.com/Vermont-Secure-Computing/decentralized-clock/internal/state"
)

// version is shown at startup and in the dashboard header; bump with UI changes.
const version = "0.3.0"

func main() {
	if len(os.Args) > 1 && os.Args[1] == "discover" {
		if err := discoverCmd(os.Args[2:]); err != nil {
			log.Fatal(err)
		}
		return
	}
	cfgPath := flag.String("config", "powclock.toml", "config file")
	guiAddr := flag.String("gui", "", "dashboard listen address (overrides config; \"off\" disables)")
	listPresets := flag.Bool("presets", false, "list built-in chain presets and protocols, then exit")
	flag.Parse()

	if *listPresets {
		names := make([]string, 0, len(chain.Presets))
		for k := range chain.Presets {
			names = append(names, k)
		}
		sort.Strings(names)
		fmt.Println("protocols:", strings.Join(chain.Protocols(), ", "))
		for _, n := range names {
			p := chain.Presets[n]
			fmt.Printf("  %-14s protocol=%-8s group=%-10s target=%s\n", n, p.Protocol, p.Group, p.TargetInterval)
		}
		return
	}

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("powclock %s", version)
	clock := localclock.New()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	store, err := state.Open(cfg.StateFile)
	if err != nil {
		log.Printf("state file %s: %v (starting without stored tips)", cfg.StateFile, err)
		store, _ = state.Open("")
	}
	specByName := map[string]chain.Spec{}
	peers.SetStore(store)

	var streams []chain.Stream
	ann := make(chan chain.Announcement, 4096)
	for i := range cfg.Chains {
		spec := &cfg.Chains[i]
		if tip, ok := store.Get(spec.Name); ok {
			spec.ResumeHash, spec.ResumeTime = tip.Hash, tip.Timestamp
			log.Printf("chain %s: stored tip from %s ago", spec.Name, tip.Age().Round(time.Second))
		}
		specByName[spec.Name] = *spec
		c, err := chain.New(*spec, clock.Now)
		if err != nil {
			log.Fatal(err)
		}
		streams = append(streams, spec.Streams()...)
		go c.Run(ctx, ann)
		pol := peers.Defaults(spec.PeerPolicy)
		log.Printf("chain %s: protocol %s, %d pinned peer(s), policy %s (+%d discovered), streams %v",
			spec.Name, spec.Protocol, len(spec.Peers), pol.Mode, pol.Extra, names(spec.Streams()))
	}

	book := arrivals.NewBook(cfg.Chains)
	ecfg := estimator.DefaultConfig(cfg.Window.Seconds())
	ecfg.RejectK = cfg.RejectK
	ecfg.Start = clock.Now()
	est := estimator.New(ecfg, streams)

	if *guiAddr != "" {
		cfg.GUI = *guiAddr
	}
	dash := &gui.Server{
		Estimate:  func() estimator.Result { return est.Estimate(clock.Now()) },
		PeerStats: book.Peers,
		LocalNow:  clock.Now,
		Window:    cfg.Window,
		Config:    *cfgPath,
		Version:   version,
	}
	for _, sp := range cfg.Chains {
		if sp.Protocol == "sim" {
			dash.Demo = true
		}
	}
	if cfg.GUI != "" && cfg.GUI != "off" {
		ln, err := net.Listen("tcp", cfg.GUI)
		if err != nil {
			// Usually another powclock (e.g. the demo) already holds the port,
			// and the browser would silently show that instance instead.
			fmt.Fprintf(os.Stderr, "\n*** dashboard NOT started: %v\n*** another powclock may be running on %s; stop it or use -gui 127.0.0.1:<port>\n\n", err, cfg.GUI)
			log.Printf("dashboard NOT started: %v", err)
		} else {
			srv := &http.Server{Handler: dash.Handler()}
			go srv.Serve(ln)
			log.Printf("dashboard: http://%s/", ln.Addr())
			defer srv.Close()
		}
	}

	var logw *csv.Writer
	if cfg.LogFile != "" {
		f, err := os.OpenFile(cfg.LogFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			log.Fatal(err)
		}
		defer f.Close()
		logw = csv.NewWriter(f)
		if st, _ := f.Stat(); st.Size() == 0 {
			logw.Write([]string{"stream", "hash", "local_arrival", "header_timestamp", "first_peer"})
			logw.Flush()
		}
		defer logw.Flush()
	}

	tick := time.NewTicker(cfg.ReportInterval)
	defer tick.Stop()
	saveTick := time.NewTicker(time.Minute)
	defer saveTick.Stop()
	sampleTick := time.NewTicker(10 * time.Second)
	defer sampleTick.Stop()
	defer store.Save()
	for {
		select {
		case <-ctx.Done():
			return
		case <-sampleTick.C:
			dash.Sample()
		case <-saveTick.C:
			if err := store.Save(); err != nil {
				log.Printf("state file: %v", err)
			}
		case a := <-ann:
			if a.Seed {
				sp := specByName[a.Chain]
				ts := float64(a.Header.Timestamp.UnixNano()) / 1e9
				if st := sp.StreamFor(a.Header); st != "" {
					est.Seed(st, a.Local, ts, sp.TargetInterval.Seconds(), sp.TimestampSigma)
				}
				store.Update(a.Chain, a.Hash, a.Header.Timestamp.Unix(), a.Local)
				continue
			}
			if o, ok := book.Add(a); ok {
				store.Update(o.Chain, o.Hash, int64(o.Timestamp), o.Local)
				est.Add(o.Stream, o.Local, o.Timestamp)
				dash.AddBlock(o)
				if logw != nil {
					logw.Write([]string{o.Stream, o.Hash, strconv.FormatFloat(o.Local, 'f', 6, 64),
						strconv.FormatFloat(o.Timestamp, 'f', 0, 64), o.FirstPeer})
					logw.Flush()
				}
			}
		case <-tick.C:
			report(est.Estimate(clock.Now()))
		}
	}
}

func names(s []chain.Stream) []string {
	out := make([]string, len(s))
	for i, x := range s {
		out[i] = x.Name
	}
	return out
}

func ppm(y float64) string {
	if math.IsNaN(y) {
		return "     -"
	}
	return fmt.Sprintf("%+8.1f", y*1e6)
}

func report(r estimator.Result) {
	fmt.Printf("\n%s local\n", localclock.ToTime(r.Now).Format(time.RFC3339Nano))
	if !math.IsNaN(r.Correction) {
		t := localclock.ToTime(r.Now + r.Correction)
		fmt.Printf("  PoW time   %s   (local %+.3f s ± %.3f)   vs system clock %+.3f s\n",
			t.Format(time.RFC3339Nano), r.Correction, r.CorrSigma, float64(time.Until(t))/1e9*-1)
	}
	if r.SeedOnly {
		fmt.Printf("  (seeded from chain tips only; refining as live blocks arrive)\n")
	}
	fmt.Printf("  frequency  timestamp mode %s ppm ± %.1f   rate mode %s ppm ± %.0f\n",
		ppm(r.StampY), r.StampSigma*1e6, ppm(r.RateY), r.RateSigma*1e6)
	fmt.Printf("  %-22s %7s %14s %8s %10s\n", "stream", "blocks", "bias s", "noise s", "rate ppm")
	for _, s := range r.Streams {
		flag := ""
		if s.Rejected {
			flag = "  QUARANTINED"
		}
		if s.Gated > 0 {
			flag += fmt.Sprintf("  (%d gated)", s.Gated)
		}
		if s.Seed {
			fmt.Printf("  %-22s %7s %+14.1f %8s %10s  (tip seed: correction)\n", s.Name, "-", s.Correction, "-", "-")
			continue
		}
		bias := "             -"
		if !math.IsNaN(s.Bias) {
			bias = fmt.Sprintf("%+8.1f ±%4.1f", s.Bias, s.BiasSigma)
		}
		fmt.Printf("  %-22s %7d %14s %8.1f %10s%s\n", s.Name, s.Blocks, bias, s.Noise, ppm(s.RateY), flag)
	}
}
