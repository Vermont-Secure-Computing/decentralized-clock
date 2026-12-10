package discover

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Vermont-Secure-Computing/decentralized-clock/internal/chain"
)

type fake map[string]chain.PeerInfo

func (f fake) Probe(_ context.Context, a string) (chain.PeerInfo, error) {
	p, ok := f[a]
	if !ok {
		return chain.PeerInfo{Addr: a}, errors.New("refused")
	}
	p.Addr = a
	return p, nil
}

func TestFlagsAndDiversity(t *testing.T) {
	f := fake{
		"10.1.0.1:1": {Height: 1000, RTT: 10 * time.Millisecond, UserAgent: "/Good:1/"},
		"10.1.0.2:1": {Height: 1000, RTT: 5 * time.Millisecond, UserAgent: "/Good:1/"}, // same /16, faster
		"10.2.0.1:1": {Height: 1001, RTT: 20 * time.Millisecond, UserAgent: "/Good:1/"},
		"10.3.0.1:1": {Height: 400, RTT: 1 * time.Millisecond, UserAgent: "/Good:1/"},     // wrong height
		"10.4.0.1:1": {Height: 1000, RTT: 2 * time.Millisecond, UserAgent: "/Bad:7.2.0/"}, // suspect agent
	}
	spec := chain.Spec{Name: "x", TargetInterval: 600 * time.Second,
		Params: map[string]any{"suspect_user_agents": []any{"Bad:7.2.0"}}}
	var cands []string
	for k := range f {
		cands = append(cands, k)
	}
	cands = append(cands, "10.9.9.9:1")
	var out bytes.Buffer
	if err := Run(context.Background(), spec, f, Options{MaxProbe: 100, Pick: 8, Extra: cands}, &out); err != nil {
		t.Fatal(err)
	}
	s := out.String()
	want := `peers = ["10.1.0.2:1", "10.2.0.1:1"]`
	if !strings.Contains(s, want) {
		t.Fatalf("want %s in:\n%s", want, s)
	}
	if !strings.Contains(s, "suspect user agent") || !strings.Contains(s, "from median") {
		t.Fatalf("flags missing:\n%s", s)
	}
}
