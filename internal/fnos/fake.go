package fnos

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"docklaunch/internal/domain"
)

// FakeCLI is an in-memory CLI implementation serving two purposes:
//
//  1. Unit tests: every orchestration branch is covered in milliseconds
//     without a real fnOS device.
//  2. Deterministic call-order assertions via the recorded Calls slice.
type FakeCLI struct {
	mu sync.Mutex

	// AvailableFlag is the value returned by Available().
	AvailableFlag bool
	// ListErr, when set, is returned by List() to simulate a broken
	// app-center CLI.
	ListErr error
	// Volume and VolumeErr drive DefaultVolume().
	Volume    int
	VolumeErr error
	// Apps maps app name to mutable state; entries double as List output.
	Apps map[string]*FakeApp
	// Calls records received commands as "verb args" strings, guarded by mu.
	Calls []string
}

// FakeApp is one installed app in FakeCLI.
type FakeApp struct {
	State AppState
}

// NewFakeCLI returns an available fake with no installed apps.
func NewFakeCLI() *FakeCLI {
	return &FakeCLI{
		AvailableFlag: true,
		Volume:        1,
		Apps:          map[string]*FakeApp{},
	}
}

func (f *FakeCLI) record(format string, args ...any) {
	f.Calls = append(f.Calls, fmt.Sprintf(format, args...))
}

// Seed pre-registers an app.
func (f *FakeCLI) Seed(appName string, state AppState) *FakeCLI {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Apps[appName] = &FakeApp{State: state}
	return f
}

// CallLog returns a snapshot of the recorded call sequence.
func (f *FakeCLI) CallLog() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.Calls))
	copy(out, f.Calls)
	return out
}

// HasCall reports whether a call starting with prefix was recorded.
func (f *FakeCLI) HasCall(prefix string) bool {
	for _, c := range f.CallLog() {
		if len(c) >= len(prefix) && c[:len(prefix)] == prefix {
			return true
		}
	}
	return false
}

// Available implements CLI.
func (f *FakeCLI) Available() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.AvailableFlag
}

// DefaultVolume implements CLI.
func (f *FakeCLI) DefaultVolume() (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("default-volume")
	if f.VolumeErr != nil {
		return 0, f.VolumeErr
	}
	if f.Volume <= 0 {
		return 1, nil
	}
	return f.Volume, nil
}

// List implements CLI: sorted app names, or the injected error.
func (f *FakeCLI) List() ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("list")
	if f.ListErr != nil {
		return nil, f.ListErr
	}
	out := make([]string, 0, len(f.Apps))
	for name := range f.Apps {
		out = append(out, name)
	}
	sort.Strings(out)
	return out, nil
}

// Status implements CLI.
func (f *FakeCLI) Status(appName string) (AppState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("status %s", appName)
	if app, ok := f.Apps[appName]; ok {
		return app.State, nil
	}
	return StateStopped, nil
}

// Start implements CLI.
func (f *FakeCLI) Start(appName string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("start %s", appName)
	if app, ok := f.Apps[appName]; ok {
		app.State = StateRunning
	}
	return nil
}

// Stop implements CLI.
func (f *FakeCLI) Stop(appName string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("stop %s", appName)
	if app, ok := f.Apps[appName]; ok {
		app.State = StateStopped
	}
	return nil
}

// InstallLocal implements CLI. It reads the package name back from the
// built manifest so tests also verify BuildPackage wrote it correctly,
// then registers the app as running.
func (f *FakeCLI) InstallLocal(dir string, volume int) error {
	name, err := readManifestAppName(dir)
	if err != nil {
		return fmt.Errorf("FakeCLI: %w", err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("install-local %s volume=%d dir=%s", name, volume, dir)
	f.Apps[name] = &FakeApp{State: StateRunning}
	return nil
}

// Uninstall implements CLI: non-managed names are refused, managed names
// are removed from the map.
func (f *FakeCLI) Uninstall(appName string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("uninstall %s", appName)
	if !domain.IsManagedApp(appName) {
		return fmt.Errorf("%w: %q", ErrRefused, appName)
	}
	delete(f.Apps, appName)
	return nil
}

// readManifestAppName parses the appname field from a built manifest.
func readManifestAppName(dir string) (string, error) {
	data, err := os.ReadFile(filepath.Join(dir, "manifest"))
	if err != nil {
		return "", fmt.Errorf("read manifest: %w", err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		key, value, found := strings.Cut(line, "=")
		if !found || strings.TrimSpace(key) != "appname" {
			continue
		}
		name := strings.TrimSpace(value)
		if name == "" {
			return "", fmt.Errorf("manifest appname is empty")
		}
		return name, nil
	}
	return "", fmt.Errorf("manifest has no appname")
}
