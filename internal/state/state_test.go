package state

import (
	"path/filepath"
	"testing"
)

func TestRoundTripAndNewerWins(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.json")
	s, _ := Open(p)
	s.Update("btc", "aa", 100, 1)
	s.Update("btc", "old", 50, 2) // older: ignored
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	s2, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	if tip, ok := s2.Get("btc"); !ok || tip.Hash != "aa" || tip.Timestamp != 100 {
		t.Fatalf("%+v", tip)
	}
}
