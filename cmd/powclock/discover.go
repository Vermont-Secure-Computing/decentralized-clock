package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"

	"github.com/Vermont-Secure-Computing/decentralized-clock/internal/chain"
	"github.com/Vermont-Secure-Computing/decentralized-clock/internal/config"
	"github.com/Vermont-Secure-Computing/decentralized-clock/internal/discover"
)

func discoverCmd(args []string) error {
	fs := flag.NewFlagSet("discover", flag.ExitOnError)
	cfgPath := fs.String("config", "", "take the chain definition from this config instead of the presets")
	maxProbe := fs.Int("probe", 60, "max candidates to probe")
	pick := fs.Int("n", 8, "peers to suggest")
	extra := fs.String("candidates", "", "comma-separated extra candidate addresses")
	noSeeds := fs.Bool("noseeds", false, "skip DNS and fixed seeds; probe only -candidates")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: powclock discover [flags] <chain>\n\nResolves the chain's DNS seeds, handshakes with candidates, and prints a peer list to review.")
		fs.PrintDefaults()
	}
	fs.Parse(args)
	if fs.NArg() != 1 {
		fs.Usage()
		os.Exit(2)
	}
	name := fs.Arg(0)

	spec, ok := chain.Presets[name]
	if *cfgPath != "" {
		cfg, err := config.Load(*cfgPath)
		if err != nil {
			return err
		}
		ok = false
		for _, s := range cfg.Chains {
			if s.Name == name {
				spec, ok = s, true
			}
		}
	}
	if !ok {
		return fmt.Errorf("unknown chain %q", name)
	}
	c, err := chain.New(spec, func() float64 { return 0 })
	if err != nil {
		return err
	}
	prober, ok := c.(chain.Prober)
	if !ok {
		return fmt.Errorf("protocol %q does not support discovery yet", spec.Protocol)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	var ex []string
	if *extra != "" {
		ex = strings.Split(*extra, ",")
	}
	if *noSeeds {
		spec.Params = copyWithout(copyWithout(spec.Params, "dns_seeds"), "seed_nodes")
	}
	return discover.Run(ctx, spec, prober, discover.Options{MaxProbe: *maxProbe, Pick: *pick, Extra: ex}, os.Stdout)
}

func copyWithout(m map[string]any, drop string) map[string]any {
	out := map[string]any{}
	for k, v := range m {
		if k != drop {
			out[k] = v
		}
	}
	return out
}
