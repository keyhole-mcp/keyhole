package profile

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

const touchInterval = time.Minute

// Store is a mutex-guarded profile set persisted as one JSON file (0600).
type Store struct {
	path string

	mu       sync.Mutex
	profiles map[string]Profile
	dirty    bool // in-memory touches not yet persisted
	lastSave time.Time
	now      func() time.Time
}

// Open loads the store at path, creating the parent directory (0700). A
// missing file yields an empty store; an unparseable one is an error.
func Open(path string) (*Store, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	if err := os.Chmod(dir, 0o700); err != nil { //nolint:gosec // G302: a directory, owner-only; it needs the x bit
		return nil, err
	}
	s := &Store{path: path, profiles: map[string]Profile{}, now: time.Now}
	data, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return s, nil
	case err != nil:
		return nil, err
	}
	var list []Profile
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	for _, p := range list {
		s.profiles[p.ID] = p
	}
	return s, nil
}

// Put stores p and persists the store atomically.
func (s *Store) Put(p Profile) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.copyMapLocked()
	next[p.ID] = p.clone()
	return s.commitLocked(next)
}

// Get returns a copy of the profile.
func (s *Store) Get(id string) (Profile, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.profiles[id]
	if !ok {
		return Profile{}, false
	}
	return p.clone(), true
}

// Delete removes the profile and persists.
func (s *Store) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.profiles[id]; !ok {
		return nil
	}
	next := s.copyMapLocked()
	delete(next, id)
	return s.commitLocked(next)
}

// List returns copies of all profiles sorted by id.
func (s *Store) List() []Profile {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Profile, 0, len(s.profiles))
	for _, p := range s.profiles {
		out = append(out, p.clone())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Touch records use at t. It always updates memory and persists at most once
// a minute; Flush persists the remainder. Unknown ids are ignored. Persist
// errors are retried on the next touch or Flush.
func (s *Store) Touch(id string, t time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.profiles[id]
	if !ok {
		return
	}
	p.LastUsed = t
	s.profiles[id] = p
	s.dirty = true
	if s.now().Sub(s.lastSave) >= touchInterval {
		if err := s.saveLocked(s.profiles); err != nil {
			slog.Warn("persist profile touch failed", "err", err)
		}
	}
}

// Flush persists pending touches.
func (s *Store) Flush() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.dirty {
		return nil
	}
	return s.saveLocked(s.profiles)
}

func (s *Store) copyMapLocked() map[string]Profile {
	m := make(map[string]Profile, len(s.profiles)+1)
	for k, v := range s.profiles {
		m[k] = v
	}
	return m
}

// commitLocked saves next and, only on success, makes it the live state.
func (s *Store) commitLocked(next map[string]Profile) error {
	if err := s.saveLocked(next); err != nil {
		return err
	}
	s.profiles = next
	return nil
}

func (s *Store) saveLocked(profiles map[string]Profile) error {
	list := make([]Profile, 0, len(profiles))
	for _, p := range profiles {
		list = append(list, p)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(s.path), ".profiles-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	fail := func(err error) error {
		_ = tmp.Close()
		_ = os.Remove(name)
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		return fail(err)
	}
	if _, err := tmp.Write(data); err != nil {
		return fail(err)
	}
	if err := tmp.Sync(); err != nil {
		return fail(err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return err
	}
	if err := os.Rename(name, s.path); err != nil {
		_ = os.Remove(name)
		return err
	}
	if err := syncDir(filepath.Dir(s.path)); err != nil {
		return err
	}
	s.dirty = false
	s.lastSave = s.now()
	return nil
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	if err := d.Sync(); err != nil {
		_ = d.Close()
		return err
	}
	return d.Close()
}
