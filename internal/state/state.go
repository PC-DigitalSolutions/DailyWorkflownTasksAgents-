// Package state is a small JSON key/value store kept in the state folder,
// used for "when did this agent last run" and de-duplication.
package state

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

type Store struct {
	path string
	Data struct {
		LastRun map[string]time.Time `json:"last_run"`
		Seen    map[string]time.Time `json:"seen"` // keys already handled
	}
}

func Open(dir string) (*Store, error) {
	s := &Store{path: filepath.Join(dir, "state.json")}
	b, err := os.ReadFile(s.path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if len(b) > 0 {
		if err := json.Unmarshal(b, &s.Data); err != nil {
			return nil, err
		}
	}
	if s.Data.LastRun == nil {
		s.Data.LastRun = map[string]time.Time{}
	}
	if s.Data.Seen == nil {
		s.Data.Seen = map[string]time.Time{}
	}
	return s, nil
}

// Due reports whether at least every has passed since agent last ran.
func (s *Store) Due(agent string, every time.Duration) bool {
	return time.Since(s.Data.LastRun[agent]) >= every
}

func (s *Store) MarkRun(agent string) { s.Data.LastRun[agent] = time.Now().UTC() }

func (s *Store) Seen(key string) bool { _, ok := s.Data.Seen[key]; return ok }

func (s *Store) MarkSeen(key string) { s.Data.Seen[key] = time.Now().UTC() }

func (s *Store) Save() error {
	// Forget keys older than 30 days so the file stays small.
	for k, t := range s.Data.Seen {
		if time.Since(t) > 30*24*time.Hour {
			delete(s.Data.Seen, k)
		}
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(s.Data, "", "  ")
	return os.WriteFile(s.path, b, 0o644)
}
