package store

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"docklaunch/internal/domain"
)

const (
	configFile = "config.json"
	targetsDir = "targets"
)

type payload struct {
	Settings  domain.Settings                              `json:"settings"`
	Overrides map[domain.ServiceKey]domain.ServiceOverride `json:"overrides"`
	Shortcuts []domain.ShortcutRecord                      `json:"shortcuts"`
}

// Store is a mutex-guarded configuration store rooted at one directory.
type Store struct {
	mu   sync.RWMutex
	dir  string
	data payload
}

// Open loads the store rooted at dir, creating and initializing it when
// needed. An empty dir falls back to "data".
func Open(dir string) (*Store, error) {
	if dir == "" {
		dir = "data"
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("store: create dir %s: %w", dir, err)
	}
	s := &Store{dir: dir}
	if err := s.load(); err != nil {
		return nil, err
	}
	return s, nil
}

// Dir returns the store data directory.
func (s *Store) Dir() string { return s.dir }

func (s *Store) load() error {
	path := filepath.Join(s.dir, configFile)
	data, err := os.ReadFile(path)
	if err != nil {
		if !os.IsNotExist(err) {
			return fmt.Errorf("store: read %s: %w", path, err)
		}
		data = nil
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		data = nil
	}
	corrupt := false
	var p payload
	if data != nil {
		if err := json.Unmarshal(data, &p); err != nil {
			corrupt = true
		}
	}
	if corrupt {
		backup := filepath.Join(s.dir, fmt.Sprintf("%s.corrupt-%s", configFile, time.Now().UTC().Format("20060102-150405")))
		_ = os.Rename(path, backup)
		p = payload{}
	}
	if p.Settings == (domain.Settings{}) {
		p.Settings = domain.DefaultSettings()
	}
	p.Settings.Normalize()
	if p.Overrides == nil {
		p.Overrides = make(map[domain.ServiceKey]domain.ServiceOverride)
	}
	for key, ov := range p.Overrides {
		ov.Normalize()
		p.Overrides[key] = ov
	}
	kept := make([]domain.ShortcutRecord, 0, len(p.Shortcuts))
	for _, r := range p.Shortcuts {
		if r.Validate() == nil {
			kept = append(kept, r)
		}
	}
	p.Shortcuts = kept
	s.data = p
	if corrupt || data == nil {
		if err := s.persistLocked(); err != nil {
			return err
		}
	}
	return nil
}

// Settings returns a copy of the current settings.
func (s *Store) Settings() domain.Settings {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.data.Settings
}

// SetSettings normalizes and persists the settings.
func (s *Store) SetSettings(st domain.Settings) error {
	st.Normalize()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data.Settings = st
	return s.persistLocked()
}

// Override returns the override stored for key.
func (s *Store) Override(key domain.ServiceKey) (domain.ServiceOverride, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ov, ok := s.data.Overrides[key]
	return ov, ok
}

// Overrides returns a copy of all stored overrides.
func (s *Store) Overrides() map[domain.ServiceKey]domain.ServiceOverride {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[domain.ServiceKey]domain.ServiceOverride, len(s.data.Overrides))
	for key, ov := range s.data.Overrides {
		out[key] = ov
	}
	return out
}

// SetOverride normalizes and persists the override for key.
func (s *Store) SetOverride(key domain.ServiceKey, ov domain.ServiceOverride) error {
	if key == "" {
		return fmt.Errorf("store: %w: service key must not be empty", domain.ErrValidation)
	}
	ov.Normalize()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.Overrides == nil {
		s.data.Overrides = make(map[domain.ServiceKey]domain.ServiceOverride)
	}
	s.data.Overrides[key] = ov
	return s.persistLocked()
}

// DeleteOverride removes the override for key; a missing key is ErrNotFound.
func (s *Store) DeleteOverride(key domain.ServiceKey) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.data.Overrides[key]; !ok {
		return fmt.Errorf("store: %w: no override for %q", domain.ErrNotFound, key)
	}
	delete(s.data.Overrides, key)
	return s.persistLocked()
}

// Shortcuts returns a copy of all records sorted by CreatedAt ascending,
// stable by slug.
func (s *Store) Shortcuts() []domain.ShortcutRecord {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]domain.ShortcutRecord, len(s.data.Shortcuts))
	copy(out, s.data.Shortcuts)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt < out[j].CreatedAt
		}
		return out[i].Slug < out[j].Slug
	})
	return out
}

// Shortcut returns the record with the given slug.
func (s *Store) Shortcut(slug string) (domain.ShortcutRecord, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.findShortcutLocked(func(r domain.ShortcutRecord) bool { return r.Slug == slug })
}

// ShortcutByApp returns the record with the given app name.
func (s *Store) ShortcutByApp(appName string) (domain.ShortcutRecord, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.findShortcutLocked(func(r domain.ShortcutRecord) bool { return r.AppName == appName })
}

// ShortcutByKey returns the record bound to the given service key.
func (s *Store) ShortcutByKey(key domain.ServiceKey) (domain.ShortcutRecord, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.findShortcutLocked(func(r domain.ShortcutRecord) bool { return r.Key == key })
}

func (s *Store) findShortcutLocked(match func(domain.ShortcutRecord) bool) (domain.ShortcutRecord, bool) {
	for _, r := range s.data.Shortcuts {
		if match(r) {
			return r, true
		}
	}
	return domain.ShortcutRecord{}, false
}

// UpsertShortcut inserts or updates the record matching r.Slug. AppName
// defaults to the managed app name for the slug; CreatedAt is preserved
// from the existing record when updating; both timestamps are managed by
// the store in RFC3339 UTC.
func (s *Store) UpsertShortcut(r domain.ShortcutRecord) (domain.ShortcutRecord, error) {
	if r.AppName == "" {
		r.AppName = domain.AppName(r.Slug)
	}
	if err := r.Validate(); err != nil {
		return domain.ShortcutRecord{}, err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, existing := range s.data.Shortcuts {
		if existing.Slug != r.Slug {
			continue
		}
		r.CreatedAt = existing.CreatedAt
		r.UpdatedAt = now
		s.data.Shortcuts[i] = r
		if err := s.persistLocked(); err != nil {
			return domain.ShortcutRecord{}, err
		}
		return r, nil
	}
	r.CreatedAt = now
	r.UpdatedAt = now
	s.data.Shortcuts = append(s.data.Shortcuts, r)
	if err := s.persistLocked(); err != nil {
		return domain.ShortcutRecord{}, err
	}
	return r, nil
}

// DeleteShortcut removes and returns the record with the given slug; a
// missing slug is ErrNotFound.
func (s *Store) DeleteShortcut(slug string) (domain.ShortcutRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, r := range s.data.Shortcuts {
		if r.Slug != slug {
			continue
		}
		removed := r
		s.data.Shortcuts = append(s.data.Shortcuts[:i], s.data.Shortcuts[i+1:]...)
		if err := s.persistLocked(); err != nil {
			return domain.ShortcutRecord{}, err
		}
		return removed, nil
	}
	return domain.ShortcutRecord{}, fmt.Errorf("store: %w: shortcut %q", domain.ErrNotFound, slug)
}

// ClearShortcuts removes saved desktop records while retaining settings and service overrides.
func (s *Store) ClearShortcuts() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	previous := s.data.Shortcuts
	s.data.Shortcuts = nil
	if err := s.persistLocked(); err != nil {
		s.data.Shortcuts = previous
		return err
	}
	return nil
}

// WriteTarget validates the slug, sanitizes the URL, and writes
// <targetsDir>/<slug>.url unless the file already holds the same content.
func (s *Store) WriteTarget(slug, url string) error {
	if err := domain.ValidateSlug(slug); err != nil {
		return err
	}
	clean := strings.TrimSpace(domain.SanitizeURL(url))
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.writeTargetLocked(slug, clean)
}

func (s *Store) writeTargetLocked(slug, url string) error {
	dir := filepath.Join(s.dir, targetsDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("store: create %s: %w", dir, err)
	}
	path := filepath.Join(dir, slug+".url")
	if existing, err := os.ReadFile(path); err == nil && strings.TrimSpace(string(existing)) == url {
		return nil
	}
	return writeFileAtomic(path, []byte(url+"\n"), 0o644)
}

// RemoveTarget deletes <targetsDir>/<slug>.url, ignoring a missing file.
func (s *Store) RemoveTarget(slug string) error {
	path := filepath.Join(s.dir, targetsDir, slug+".url")
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("store: remove %s: %w", path, err)
	}
	return nil
}

// RefreshTargets rewrites the targets directory to match urls: every entry
// is written and every pre-existing .url file not named in urls is removed.
func (s *Store) RefreshTargets(urls map[string]string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	dir := filepath.Join(s.dir, targetsDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("store: create %s: %w", dir, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("store: list %s: %w", dir, err)
	}
	stale := make(map[string]bool)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".url") {
			continue
		}
		stale[entry.Name()] = true
	}
	for slug, url := range urls {
		if err := s.writeTargetLocked(slug, strings.TrimSpace(domain.SanitizeURL(url))); err != nil {
			return err
		}
		delete(stale, slug+".url")
	}
	for name := range stale {
		if err := os.Remove(filepath.Join(dir, name)); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("store: remove stale target %s: %w", name, err)
		}
	}
	return nil
}

// persistLocked writes the full payload to config.json atomically. The
// caller must hold s.mu for writing.
func (s *Store) persistLocked() error {
	data, err := json.MarshalIndent(s.data, "", "  ")
	if err != nil {
		return fmt.Errorf("store: encode config: %w", err)
	}
	data = append(data, '\n')
	return writeFileAtomic(filepath.Join(s.dir, configFile), data, 0o644)
}
