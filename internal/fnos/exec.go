package fnos

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"time"

	"docklaunch/internal/domain"
)

// cliCandidates lists the usual install locations of the app-center command
// line tool, ordered by how close they are to the real runtime.
var cliCandidates = []string{
	"/var/apps/appcenter/target/bin/appcenter-cli",
	"/usr/bin/appcenter-cli",
	"/usr/local/bin/appcenter-cli",
	"/host/root/usr/bin/appcenter-cli",
	"/host/root/var/apps/appcenter/target/bin/appcenter-cli",
}

// envOverride names the environment variable that points at a specific
// appcenter-cli binary (tests, custom installs).
const envOverride = "DOCKLAUNCH_APPCENTER_CLI"

// Command timeouts. Install/uninstall touch the package manager and get a
// generous budget; queries stay short so API responses do not stall.
const (
	queryTimeout  = 10 * time.Second
	mutateTimeout = 3 * time.Minute
)

// ExecCLI runs the real appcenter-cli binary via os/exec.
type ExecCLI struct {
	path string
	ctx  context.Context
}

// NewExecCLI probes the known locations and returns a CLI handle. When no
// binary exists the returned instance reports Available() == false and the
// caller degrades gracefully (build-only mode).
func NewExecCLI() *ExecCLI {
	if p := os.Getenv(envOverride); p != "" {
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			slog.Info("using appcenter-cli from environment", "path", p)
			return &ExecCLI{path: p}
		}
		slog.Warn("environment override points at an unusable file, probing defaults", "path", p)
	}
	for _, p := range cliCandidates {
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			slog.Info("detected appcenter-cli", "path", p)
			return &ExecCLI{path: p}
		}
	}
	slog.Info("appcenter-cli not found; running in build-only mode")
	return &ExecCLI{}
}

// Available reports whether the command line tool was found.
func (c *ExecCLI) Available() bool { return c != nil && c.path != "" }

// Path returns the probed executable path (diagnostics).
func (c *ExecCLI) Path() string {
	if c == nil {
		return ""
	}
	return c.path
}

// WithContext bounds a sequence of app-center commands with a shared deadline.
func (c *ExecCLI) WithContext(ctx context.Context) *ExecCLI {
	return &ExecCLI{path: c.path, ctx: ctx}
}

// run executes one command and returns its combined output.
func (c *ExecCLI) run(timeout time.Duration, dir string, args ...string) ([]byte, error) {
	if !c.Available() {
		return nil, ErrCLIUnavailable
	}
	parent := c.ctx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	// Argument array only: never build a shell string.
	cmd := exec.CommandContext(ctx, c.path, args...)
	cmd.WaitDelay = 2 * time.Second
	if dir != "" {
		cmd.Dir = dir
	}
	out, err := cmd.CombinedOutput()
	if ctx.Err() == context.DeadlineExceeded {
		return out, fmt.Errorf("appcenter-cli %s timed out after %s", args[0], timeout)
	}
	return out, err
}

// DefaultVolume queries the default install volume.
func (c *ExecCLI) DefaultVolume() (int, error) {
	out, err := c.run(queryTimeout, "", "default-volume")
	if err != nil {
		return 0, fmt.Errorf("appcenter-cli default-volume failed: %w (%s)", err, CleanCLIOutput(string(out)))
	}
	return ParseDefaultVolume(string(out))
}

// List returns the app names registered in the app center.
func (c *ExecCLI) List() ([]string, error) {
	out, err := c.run(queryTimeout, "", "list")
	if err != nil {
		return nil, fmt.Errorf("appcenter-cli list failed: %w (%s)", err, CleanCLIOutput(string(out)))
	}
	return ParseAppList(string(out)), nil
}

// Status returns one app's runtime state.
func (c *ExecCLI) Status(appName string) (AppState, error) {
	if err := domain.ValidateAppName(appName); err != nil {
		return StateUnknown, err
	}
	out, err := c.run(queryTimeout, "", "status", appName)
	if err != nil {
		return StateUnknown, fmt.Errorf("appcenter-cli status %s failed: %w (%s)", appName, err, CleanCLIOutput(string(out)))
	}
	return ParseAppState(string(out)), nil
}

// Start launches the app; already-running output is treated as success
// (idempotent semantics).
func (c *ExecCLI) Start(appName string) error {
	if err := domain.ValidateAppName(appName); err != nil {
		return err
	}
	out, err := c.run(mutateTimeout, "", "start", appName)
	if err != nil {
		if isAlreadyRunning(err, out) {
			return nil
		}
		return fmt.Errorf("appcenter-cli start %s failed: %w (%s)", appName, err, CleanCLIOutput(string(out)))
	}
	return nil
}

// Stop stops the app; not-running output is treated as success.
func (c *ExecCLI) Stop(appName string) error {
	if err := domain.ValidateAppName(appName); err != nil {
		return err
	}
	out, err := c.run(mutateTimeout, "", "stop", appName)
	if err != nil {
		if isAlreadyStopped(err, out) {
			return nil
		}
		return fmt.Errorf("appcenter-cli stop %s failed: %w (%s)", appName, err, CleanCLIOutput(string(out)))
	}
	return nil
}

// InstallLocal installs the package tree rooted at dir.
func (c *ExecCLI) InstallLocal(dir string, volume int) error {
	if volume <= 0 {
		volume = 1
	}
	out, err := c.run(mutateTimeout, dir, "install-local", "--volume", fmt.Sprint(volume))
	if err != nil {
		return fmt.Errorf("appcenter-cli install-local failed: %w (%s)", err, CleanCLIOutput(string(out)))
	}
	return nil
}

// Uninstall removes an app. Hard safety gate: only packages in this
// project's namespace may ever reach the app center, so a stray argument
// cannot delete the user's other applications.
func (c *ExecCLI) Uninstall(appName string) error {
	if !domain.IsManagedApp(appName) {
		return fmt.Errorf("%w: %q", ErrRefused, appName)
	}
	out, err := c.run(mutateTimeout, "", "uninstall", appName)
	if err != nil {
		return fmt.Errorf("appcenter-cli uninstall %s failed: %w (%s)", appName, err, CleanCLIOutput(string(out)))
	}
	return nil
}

// isAlreadyRunning reports idempotent success for start.
func isAlreadyRunning(err error, out []byte) bool {
	combined := strings.ToLower(string(out) + " " + err.Error())
	return strings.Contains(combined, "already running") || strings.Contains(combined, "已运行")
}

// isAlreadyStopped reports idempotent success for stop.
func isAlreadyStopped(err error, out []byte) bool {
	combined := strings.ToLower(string(out) + " " + err.Error())
	return strings.Contains(combined, "not running") || strings.Contains(combined, "already stopped") ||
		strings.Contains(combined, "已停止") || strings.Contains(combined, "未运行")
}
