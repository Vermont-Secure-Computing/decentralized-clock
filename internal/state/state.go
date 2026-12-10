// Package state persists the last known chain tips between runs, so a
// restarting clock can catch up to the current tip in one round trip and
// seed its time estimate from the tips' timestamps.
package state

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type Tip struct {
	Hash      string `json:"hash"`
	Timestamp int64  `json:"timestamp"` // header timestamp, unix seconds
	Seen      int64  `json:"seen"`      // local reading when stored, unix seconds
}

type Store struct {
	mu    sync.Mutex
	path  string
	Tips  map[string]Tip `json:"tips"`
	dirty bool
}

// Open loads path if it exists; a missing file is an empty store.
func Open(path string) (*Store, error) {
	s := &Store{path: path, Tips: map[string]Tip{}}
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, s); err != nil {
		return nil, err
	}
	if s.Tips == nil {
		s.Tips = map[string]Tip{}
	}
	return s, nil
}

func (s *Store) Get(chain string) (Tip, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.Tips[chain]
	return t, ok
}

// Update records a tip if it is newer (by header timestamp) than the stored one.
func (s *Store) Update(chain, hash string, ts int64, seen float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if old, ok := s.Tips[chain]; ok && old.Timestamp > ts {
		return
	}
	s.Tips[chain] = Tip{Hash: hash, Timestamp: ts, Seen: int64(seen)}
	s.dirty = true
}

// Save writes atomically (temp file + rename) if anything changed.
func (s *Store) Save() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.dirty || s.path == "" {
		return nil
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	if dir := filepath.Dir(s.path); dir != "." {
		os.MkdirAll(dir, 0o755)
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.path); err != nil {
		return err
	}
	s.dirty = false
	return nil
}

// Age is a convenience for logging.
func (t Tip) Age() time.Duration { return time.Since(time.Unix(t.Timestamp, 0)) }
