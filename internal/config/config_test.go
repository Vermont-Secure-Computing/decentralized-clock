package config

import (
	"os"
	"testing"
	"time"
)

func TestExampleConfig(t *testing.T) {
	b, err := os.ReadFile("../../config.example.toml")
	if err != nil {
		t.Fatal(err)
	}
	c, err := Parse(string(b))
	if err != nil {
		t.Fatal(err)
	}
	if c.Window != 24*time.Hour || len(c.Chains) != 3 {
		t.Fatalf("window %v chains %d", c.Window, len(c.Chains))
	}
	if c.Chains[0].Name != "bitcoin" || len(c.Chains[0].Peers) != 2 || c.Chains[0].Params["magic"].(int64) != 0xd9b4bef9 {
		t.Fatalf("bitcoin: %+v", c.Chains[0])
	}
}

func TestCustomChainOverridesAndPassThrough(t *testing.T) {
	c, err := Parse(`
[[chain]]
name = "x"
protocol = "btcwire"
target_interval = 30
magic = 0x01020304
some_future_param = "kept"
peers = ['10.0.0.1:1234']
`)
	if err != nil {
		t.Fatal(err)
	}
	s := c.Chains[0]
	if s.TargetInterval != 30*time.Second || s.Params["some_future_param"] != "kept" || s.Group != "x" {
		t.Fatalf("%+v", s)
	}
}

func TestNoPeersIsAnError(t *testing.T) {
	if _, err := Parse("[[chain]]\npreset = \"bitcoin\"\n"); err == nil {
		t.Fatal("expected error")
	}
}
