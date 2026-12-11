package fnos

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"docklaunch/internal/domain"
	"docklaunch/internal/icons"
)

// Options configures a Service.
type Options struct {
	// CLI is the app-center command abstraction; nil falls back to ExecCLI.
	CLI CLI
	// DataDir is the data root holding targets/<slug>.url files.
	DataDir string
	// Icons resolves the icon set for one deploy request. It is called
	// first with the request as-is (IconID priority) and once more with an
	// empty slug as a key-derived fallback.
	Icons func(req DeployRequest) (icons.IconSet, error)
	// Now returns the current time (tests inject a fixed clock).
	Now func() time.Time
	// Logf receives progress logs.
	Logf func(format string, args ...any)
}

// Service orchestrates installs, removals and reconciliation of desktop
// shortcuts against the app center.
//
// All mutating operations run on one serial queue worker: app-center
// installs are not concurrency-safe and interleaving them on one device
// corrupts state, so every job drains through a single goroutine.
type Service struct {
	cli     CLI
	dataDir string
	icons   func(req DeployRequest) (icons.IconSet, error)
	now     func() time.Time
	logf    func(format string, args ...any)

	mu     sync.Mutex
	queue  chan func()
	closed bool
}

// NewService creates the service and starts the single worker goroutine
// draining the queue (size 64).
func NewService(opts Options) *Service {
	cli := opts.CLI
	if cli == nil {
		cli = NewExecCLI()
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	logf := opts.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}
	s := &Service{
		cli:     cli,
		dataDir: opts.DataDir,
		icons:   opts.Icons,
		now:     now,
		logf:    logf,
		queue:   make(chan func(), 64),
	}
	go s.worker()
	return s
}

// worker drains the queue serially until Close.
func (s *Service) worker() {
	for job := range s.queue {
		job()
	}
}

// Close stops the worker after the queued jobs finish. Further enqueues
// are no-ops.
func (s *Service) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.closed = true
	close(s.queue)
}

// enqueue submits a job to the serial queue; after Close it runs nothing.
func (s *Service) enqueue(job func()) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	s.queue <- job
	return true
}

// enqueueWait submits a job and blocks until it finished; returns false
// when the service was closed before the job could run.
func (s *Service) enqueueWait(job func()) bool {
	done := make(chan struct{})
	run := func() {
		defer close(done)
		job()
	}
	if !s.enqueue(run) {
		return false
	}
	<-done
	return true
}

// Available reports whether the app-center CLI was found.
func (s *Service) Available() bool { return s.cli.Available() }

// DataDir returns the configured data directory.
func (s *Service) DataDir() string { return s.dataDir }

// DeployRequest describes one desktop shortcut deployment.
type DeployRequest struct {
	Key         domain.ServiceKey
	Slug        string
	DisplayName string
	URL         string
	OpenType    string
	AllUsers    bool
	IconID      string
	Icons       icons.IconSet
}

// Deploy builds and installs a new shortcut package and returns the
// stored record. The job runs on the serial queue.
func (s *Service) Deploy(req DeployRequest) (domain.ShortcutRecord, error) {
	var (
		record domain.ShortcutRecord
		err    error
	)
	ok := s.enqueueWait(func() {
		record, err = s.deploy(req, time.Time{})
	})
	if !ok {
		return domain.ShortcutRecord{}, fmt.Errorf("fnos: service closed")
	}
	return record, err
}

// Update rebuilds and reinstalls an existing shortcut while preserving
// CreatedAt.
func (s *Service) Update(record domain.ShortcutRecord, req DeployRequest) (domain.ShortcutRecord, error) {
	var (
		out domain.ShortcutRecord
		err error
	)
	ok := s.enqueueWait(func() {
		out, err = s.deploy(req, parseRFC3339(record.CreatedAt))
	})
	if !ok {
		return domain.ShortcutRecord{}, fmt.Errorf("fnos: service closed")
	}
	return out, err
}

// deploy is the shared install path. createdAt != zero preserves the
// original creation time (Update); zero stamps a fresh Deploy.
func (s *Service) deploy(req DeployRequest, createdAt time.Time) (domain.ShortcutRecord, error) {
	slug := req.Slug
	if err := domain.ValidateSlug(slug); err != nil {
		return domain.ShortcutRecord{}, err
	}
	appName := domain.AppName(slug)

	set := s.resolveIcon(req)

	spec := PackageSpec{
		AppName:    appName,
		Title:      req.DisplayName,
		URL:        req.URL,
		TargetFile: filepath.Join(s.dataDir, "targets", slug+".url"),
		OpenType:   req.OpenType,
		AllUsers:   req.AllUsers,
		Icons:      set,
	}

	dir := s.buildDir(slug)
	defer func() {
		_ = os.RemoveAll(dir)
	}()
	if err := BuildPackage(dir, spec); err != nil {
		return domain.ShortcutRecord{}, fmt.Errorf("fnos: build package %q: %w", slug, err)
	}

	targetsDir := filepath.Join(s.dataDir, "targets")
	if err := os.MkdirAll(targetsDir, 0o755); err != nil {
		return domain.ShortcutRecord{}, fmt.Errorf("fnos: create targets dir: %w", err)
	}
	targetFile := filepath.Join(targetsDir, slug+".url")
	if err := os.WriteFile(targetFile, []byte(domain.SanitizeURL(req.URL)+"\n"), 0o644); err != nil {
		return domain.ShortcutRecord{}, fmt.Errorf("fnos: write target %s: %w", targetFile, err)
	}

	volume, err := s.cli.DefaultVolume()
	if err != nil || volume <= 0 {
		volume = 1
	}
	if err := s.cli.InstallLocal(dir, volume); err != nil {
		// Retry once: the desktop icon may have been manually removed,
		// leaving a stale registration that blocks the reinstall.
		apps, listErr := s.cli.List()
		if listErr == nil {
			for _, a := range apps {
				if a == appName {
					_ = s.cli.Stop(appName)
					_ = s.cli.Uninstall(appName)
					break
				}
			}
		}
		if err := s.cli.InstallLocal(dir, volume); err != nil {
			return domain.ShortcutRecord{}, fmt.Errorf("fnos: install %q: %w", appName, err)
		}
	}
	if err := s.cli.Start(appName); err != nil {
		s.logf("start desktop shortcut %s: %v", appName, err)
	}

	now := s.now().UTC()
	stamp := now.Format(time.RFC3339)
	record := domain.ShortcutRecord{
		Key:         req.Key,
		Slug:        slug,
		AppName:     appName,
		DisplayName: req.DisplayName,
		URL:         req.URL,
		OpenType:    req.OpenType,
		AllUsers:    req.AllUsers,
		IconID:      req.IconID,
		CreatedAt:   stamp,
		UpdatedAt:   stamp,
	}
	if !createdAt.IsZero() {
		record.CreatedAt = createdAt.Format(time.RFC3339)
	}
	s.logf("deployed desktop shortcut %s (app %s, volume %d)", slug, appName, volume)
	return record, nil
}

// resolveIcon resolves the package icon set for a deploy request.
//
// Lookup order: the request resolver with IconID first (explicit user
// choice), then the key-derived id (service icon), then the text tile
// which never fails.
func (s *Service) resolveIcon(req DeployRequest) icons.IconSet {
	if req.Icons.Valid() {
		return req.Icons
	}
	if s.icons != nil {
		if set, err := s.icons(req); err == nil && set.Valid() {
			return set
		}
		fallback := DeployRequest{Key: req.Key, Slug: req.Slug, DisplayName: req.DisplayName}
		if set, err := s.icons(fallback); err == nil && set.Valid() {
			return set
		}
	}
	return icons.FromText(req.DisplayName, string(req.Key))
}

// buildDir returns a unique temp build directory for one slug.
func (s *Service) buildDir(slug string) string {
	sum := sha256.Sum256([]byte(slug + fmt.Sprint(time.Now().UnixNano())))
	short := hex.EncodeToString(sum[:])[:8]
	return filepath.Join(os.TempDir(), "fnos-docker-launchpad-build-"+slug+"-"+short)
}

// Remove uninstalls a shortcut's app. Refuses non-managed names outright;
// an unavailable CLI is not an error (nothing to do). Runs on the serial
// queue like every other app-center mutation: uninstall racing an in-flight
// install corrupts the app-center state the queue exists to protect.
func (s *Service) Remove(slug string) error {
	var err error
	ok := s.enqueueWait(func() {
		err = s.remove(slug)
	})
	if !ok {
		return fmt.Errorf("fnos: service closed")
	}
	return err
}

func (s *Service) remove(slug string) error {
	appName := domain.AppName(slug)
	if !domain.IsManagedApp(appName) {
		return fmt.Errorf("%w: %q", ErrRefused, appName)
	}
	if !s.cli.Available() {
		return nil
	}
	apps, err := s.cli.List()
	if err != nil {
		return fmt.Errorf("fnos: list apps: %w", err)
	}
	for _, a := range apps {
		if a == appName {
			return s.cli.Uninstall(appName)
		}
	}
	return nil
}

// CleanupAll uninstalls every managed app still registered in the app
// center. A reported failure is checked against the updated app list.
func (s *Service) CleanupAll() (removed []string, err error) {
	ok := s.enqueueWait(func() {
		removed, err = s.cleanupAll()
	})
	if !ok {
		return nil, fmt.Errorf("fnos: service closed")
	}
	return removed, err
}

func (s *Service) cleanupAll() ([]string, error) {
	apps, err := s.cli.List()
	if err != nil {
		return nil, fmt.Errorf("fnos: list apps: %w", err)
	}
	managed := ExtractManagedApps(apps)
	removed := make([]string, 0, len(managed))
	failed := make(map[string]error)
	for _, appName := range managed {
		if err := s.cli.Uninstall(appName); err != nil {
			failed[appName] = err
			continue
		}
		removed = append(removed, appName)
	}
	if len(failed) == 0 {
		return removed, nil
	}

	remaining, verifyErr := s.cli.List()
	installed := make(map[string]bool, len(remaining))
	for _, appName := range remaining {
		installed[appName] = true
	}
	var failures []error
	for _, appName := range managed {
		err, ok := failed[appName]
		if !ok {
			continue
		}
		if verifyErr == nil && !installed[appName] {
			removed = append(removed, appName)
			continue
		}
		failures = append(failures, fmt.Errorf("uninstall desktop shortcut %s: %w", appName, err))
	}
	if verifyErr != nil {
		failures = append(failures, fmt.Errorf("verify desktop shortcut removal: %w", verifyErr))
	}
	return removed, errors.Join(failures...)
}

// StatusReport is one reconciliation row.
type StatusReport struct {
	Record     domain.ShortcutRecord `json:"record"`
	Status     domain.DesktopStatus  `json:"status"`
	DesiredURL string                `json:"desired_url,omitempty"`
	Detail     string                `json:"detail,omitempty"`
}

// Reconcile compares stored records against the app center and the live
// desired URLs. cli.List is called exactly once; records with an empty Key
// are standalone shortcuts whose URL is authoritative.
func (s *Service) Reconcile(records []domain.ShortcutRecord, isSourceAlive func(domain.ServiceKey) bool, desiredURL func(domain.ServiceKey) string) []StatusReport {
	reports := make([]StatusReport, 0, len(records))
	if len(records) == 0 {
		return reports
	}
	apps, err := s.cli.List()
	installed := make(map[string]bool, len(apps))
	if err == nil {
		for _, a := range apps {
			installed[a] = true
		}
	}

	for _, r := range records {
		rep := StatusReport{Record: r}
		if err != nil {
			// The app center could not be queried: report unknown rather
			// than OK so the UI surfaces the failure instead of silently
			// claiming every shortcut is fine.
			rep.Status = domain.DesktopUnknown
			rep.Detail = "app center list failed: " + err.Error()
			reports = append(reports, rep)
			continue
		}
		if !installed[r.AppName] {
			rep.Status = domain.DesktopDesktopMissing
			reports = append(reports, rep)
			continue
		}
		if r.Key != "" && isSourceAlive != nil && !isSourceAlive(r.Key) {
			rep.Status = domain.DesktopSourceMissing
			reports = append(reports, rep)
			continue
		}
		if r.Key != "" && desiredURL != nil {
			desired := desiredURL(r.Key)
			if desired != "" && desired != r.URL {
				rep.Status = domain.DesktopOutOfSync
				rep.DesiredURL = desired
				reports = append(reports, rep)
				continue
			}
		}
		rep.Status = domain.DesktopOK
		reports = append(reports, rep)
	}
	return reports
}

// parseRFC3339 parses an RFC3339 stamp, tolerating empty input.
func parseRFC3339(v string) time.Time {
	if v == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339, v)
	if err != nil {
		return time.Time{}
	}
	return t
}
