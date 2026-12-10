// Package config loads the user's TOML config and resolves chain presets.
package config

import (
	"fmt"
	"os"
	"time"

	"github.com/Vermont-Secure-Computing/decentralized-clock/internal/chain"
)

type Config struct {
	Window         time.Duration
	ReportInterval time.Duration
	LogFile        string
	RejectK        float64
	GUI            string // listen address for the dashboard; "off" disables
	StateFile      string // last known chain tips, for fast catch-up at boot; "" disables
	PeerPolicy     chain.PeerPolicy
	Chains         []chain.Spec
}

// Fields understood on a [[chain]] entry. Anything else is passed to the
// protocol as a parameter, so new protocols need no config-code changes.
var chainFields = map[string]bool{
	"preset": true, "name": true, "protocol": true, "group": true, "target_interval": true,
	"rate_sys_sigma": true, "peers": true, "enabled": true, "weight": true, "timestamp_sigma": true,
	"peer_policy": true, "extra_peers": true, "rotate_every": true, "evict_cooldown": true,
}

func Load(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(string(b))
}

func Parse(src string) (*Config, error) {
	t, err := parseTOML(src)
	if err != nil {
		return nil, err
	}
	c := &Config{Window: 24 * time.Hour, ReportInterval: time.Minute, RejectK: 5, GUI: "127.0.0.1:8077", StateFile: "powclock-state.json"}
	if c.Window, err = dur(t, "window", c.Window); err != nil {
		return nil, err
	}
	if c.ReportInterval, err = dur(t, "report_interval", c.ReportInterval); err != nil {
		return nil, err
	}
	c.LogFile, _ = t["log_file"].(string)
	if sf, ok := t["state_file"].(string); ok {
		c.StateFile = sf
	}
	if g, ok := t["gui"].(string); ok {
		c.GUI = g
	}
	if k, ok := num(t["reject_k"]); ok {
		c.RejectK = k
	}
	if c.PeerPolicy, err = policy(t, chain.PeerPolicy{}); err != nil {
		return nil, err
	}
	entries, _ := t["chain"].([]table)
	seen := map[string]bool{}
	for i, e := range entries {
		if en, ok := e["enabled"].(bool); ok && !en {
			continue
		}
		s, err := resolveChain(e)
		if err != nil {
			return nil, fmt.Errorf("[[chain]] #%d: %w", i+1, err)
		}
		if s.PeerPolicy, err = policy(e, c.PeerPolicy); err != nil { // per-chain override
			return nil, fmt.Errorf("[[chain]] #%d: %w", i+1, err)
		}
		if seen[s.Name] {
			return nil, fmt.Errorf("[[chain]] #%d: duplicate name %q", i+1, s.Name)
		}
		seen[s.Name] = true
		c.Chains = append(c.Chains, s)
	}
	if len(c.Chains) == 0 {
		return nil, fmt.Errorf("no chains enabled")
	}
	return c, nil
}

func resolveChain(e table) (chain.Spec, error) {
	var s chain.Spec
	if p, ok := e["preset"].(string); ok {
		base, found := chain.Presets[p]
		if !found {
			return s, fmt.Errorf("unknown preset %q", p)
		}
		s = base
		s.Params = map[string]any{}
		for k, v := range base.Params {
			s.Params[k] = v
		}
	} else {
		s.Params = map[string]any{}
	}
	if v, ok := e["name"].(string); ok {
		s.Name = v
	}
	if v, ok := e["protocol"].(string); ok {
		s.Protocol = v
	}
	if v, ok := e["group"].(string); ok {
		s.Group = v
	}
	if v, ok := num(e["rate_sys_sigma"]); ok {
		s.RateSysSigma = v
	}
	if v, ok := num(e["weight"]); ok {
		s.Weight = v
	}
	if v, ok := num(e["timestamp_sigma"]); ok {
		s.TimestampSigma = v
	}
	var err error
	if s.TargetInterval, err = dur(e, "target_interval", s.TargetInterval); err != nil {
		return s, err
	}
	if arr, ok := e["peers"].([]any); ok {
		for _, p := range arr {
			if ps, ok := p.(string); ok {
				s.Peers = append(s.Peers, ps)
			}
		}
	}
	for k, v := range e {
		if !chainFields[k] {
			s.Params[k] = v
		}
	}
	switch {
	case s.Name == "":
		return s, fmt.Errorf("name is required")
	case s.Protocol == "":
		return s, fmt.Errorf("%s: protocol is required", s.Name)
	case s.TargetInterval <= 0 && len(s.Substreams) == 0:
		return s, fmt.Errorf("%s: target_interval is required", s.Name)
	case len(s.Peers) == 0:
		return s, fmt.Errorf("%s: no peers listed (the peer list is yours to choose; there are no defaults)", s.Name)
	}
	if s.Group == "" {
		s.Group = s.Name
	}
	return s, nil
}

// policy reads peer_policy / extra_peers / rotate_every / evict_cooldown,
// starting from base (the global values, for per-chain overrides).
func policy(t table, base chain.PeerPolicy) (chain.PeerPolicy, error) {
	p := base
	if v, ok := t["peer_policy"].(string); ok {
		if v != "rotate" && v != "fixed" {
			return p, fmt.Errorf("peer_policy must be \"rotate\" or \"fixed\", got %q", v)
		}
		p.Mode = v
		if v == "fixed" {
			p.Extra = 0
		}
	}
	if v, ok := t["extra_peers"].(int64); ok {
		p.Extra = int(v)
	}
	var err error
	if p.RotateEvery, err = dur(t, "rotate_every", p.RotateEvery); err != nil {
		return p, err
	}
	if p.EvictCooldown, err = dur(t, "evict_cooldown", p.EvictCooldown); err != nil {
		return p, err
	}
	return p, nil
}

func num(v any) (float64, bool) {
	switch x := v.(type) {
	case int64:
		return float64(x), true
	case float64:
		return x, true
	}
	return 0, false
}

// dur accepts "90s"/"24h" strings or plain numbers of seconds.
func dur(t table, k string, def time.Duration) (time.Duration, error) {
	switch v := t[k].(type) {
	case nil:
		return def, nil
	case string:
		return time.ParseDuration(v)
	case int64:
		return time.Duration(v) * time.Second, nil
	case float64:
		return time.Duration(v * float64(time.Second)), nil
	}
	return 0, fmt.Errorf("%s: expected duration", k)
}
