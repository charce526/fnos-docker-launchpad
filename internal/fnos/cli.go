package fnos

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"docklaunch/internal/domain"
)

var (
	// ErrCLIUnavailable reports that no appcenter-cli could be located in
	// this environment (developer machine, container, or non-fnOS host).
	ErrCLIUnavailable = errors.New("appcenter-cli not available")

	// ErrRefused aliases the domain-wide refusal error: operations outside
	// the fnos-docker-launchpad. namespace must never reach the app center.
	ErrRefused = domain.ErrRefused
)

// AppState mirrors the app-center notion of a package's runtime state.
type AppState string

const (
	StateRunning  AppState = "running"
	StateStarting AppState = "starting"
	StateStopping AppState = "stopping"
	StateStopped  AppState = "stopped"
	StateUnknown  AppState = "unknown"
)

// Active reports whether the state counts as "icon should be visible".
func (s AppState) Active() bool { return s == StateRunning || s == StateStarting }

// String implements fmt.Stringer.
func (s AppState) String() string { return string(s) }

// CLI abstracts the fnOS app-center command line tool. Every method maps to
// one real command so the interface stays narrow enough to fake fully.
type CLI interface {
	// Available reports whether the command line tool exists.
	Available() bool
	// DefaultVolume returns the default install volume; callers fall back
	// to 1 when this fails.
	DefaultVolume() (int, error)
	// List returns registered app names.
	List() ([]string, error)
	// Status reports one app's runtime state.
	Status(appName string) (AppState, error)
	// Start launches the app so its desktop icon becomes visible.
	Start(appName string) error
	// Stop stops the app.
	Stop(appName string) error
	// InstallLocal installs the package tree rooted at dir.
	InstallLocal(dir string, volume int) error
	// Uninstall removes the app.
	Uninstall(appName string) error
}

// ---------------------------------------------------------------------------
// Output parsing (pure logic, unit tested)
// ---------------------------------------------------------------------------

// borderRunes lists the vertical frame characters table versions may use.
const borderRunes = "│┃║"

// boxDrawingRunes are pure table decoration characters; a line made only of
// these carries no business data and is skipped as a divider.
const boxDrawingRunes = borderRunes + "+-=┌─┬┐├┼┤└┴┘╔═╦╗╠═╬╣╚═╩╝"

// ParseAppList extracts app names from appcenter-cli list output. Three
// shapes are tolerated: bordered tables (any vertical frame characters),
// whitespace separated plain lists, and one name per line.
func ParseAppList(output string) []string {
	seen := make(map[string]bool)
	var names []string

	appendName := func(n string) {
		n = strings.TrimSpace(n)
		if n == "" || seen[n] {
			return
		}
		seen[n] = true
		names = append(names, n)
	}

	for _, rawLine := range strings.Split(output, "\n") {
		line := strings.TrimSpace(strings.Trim(rawLine, "\r"))
		if line == "" {
			continue
		}
		if isTableDivider(line) {
			continue
		}
		if strings.ContainsAny(line, borderRunes) {
			fields := strings.FieldsFunc(line, func(r rune) bool {
				return strings.ContainsRune(borderRunes, r)
			})
			for _, f := range fields {
				f = strings.TrimSpace(f)
				if f != "" {
					appendName(f)
					break // first column is the app name
				}
			}
			continue
		}
		fields := strings.Fields(line)
		if len(fields) > 0 {
			appendName(fields[0])
		}
	}
	return names
}

// isTableDivider reports whether a line is pure table frame decoration.
func isTableDivider(line string) bool {
	trimmed := strings.Trim(line, "+-= ")
	if trimmed == "" {
		return true
	}
	letters := strings.Map(func(r rune) rune {
		if strings.ContainsRune(boxDrawingRunes, r) {
			return -1
		}
		return r
	}, line)
	return strings.TrimSpace(letters) == ""
}

// ExtractManagedApps filters parsed names down to this project's managed
// namespace, preserving order and removing duplicates.
func ExtractManagedApps(names []string) []string {
	var out []string
	seen := make(map[string]bool)
	for _, n := range names {
		if !domain.IsManagedApp(n) || seen[n] {
			continue
		}
		seen[n] = true
		out = append(out, n)
	}
	return out
}

// ParseAppState classifies appcenter-cli status output into an AppState.
// Keyword matching, not equality: real output carries extra prose such as
// "app is running (pid 1234)".
func ParseAppState(output string) AppState {
	lower := strings.ToLower(output)
	switch {
	// Order matters: "stopped" and "not running" both contain "running",
	// so they must be tested first or stopped apps look active and the
	// desktop icon stays visible while opening nothing.
	case strings.Contains(lower, "stopped"), strings.Contains(lower, "not running"),
		strings.Contains(lower, "已停止"), strings.Contains(lower, "未运行"):
		return StateStopped
	case strings.Contains(lower, "stopping"), strings.Contains(lower, "停止中"):
		return StateStopping
	case strings.Contains(lower, "starting"), strings.Contains(lower, "启动中"):
		return StateStarting
	case strings.Contains(lower, "running"), strings.Contains(lower, "运行中"):
		return StateRunning
	default:
		return StateUnknown
	}
}

// CleanCLIOutput strips progress animation noise from combined command
// output so logs stay readable. Real information (error text) always
// contains letters, digits or CJK characters, so two rules suffice: drop
// lines without any of those, then drop pure "..." progress lines.
func CleanCLIOutput(output string) string {
	var kept []string
	for _, line := range strings.Split(strings.ReplaceAll(output, "\r", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if !strings.ContainsFunc(line, func(r rune) bool {
			return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') ||
				r >= 0x4E00 // CJK
		}) {
			continue
		}
		lower := strings.ToLower(line)
		if strings.HasSuffix(lower, "...") && !strings.Contains(lower, "error") && !strings.Contains(lower, "fail") {
			continue
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, "; ")
}

// volumePattern matches a (possibly signed) integer so "-1" garbage output
// is detected instead of silently parsed.
var volumePattern = regexp.MustCompile(`-?\d+`)

// ParseDefaultVolume extracts the volume number from default-volume output.
// The value must be positive; 0 and negatives count as parse failures and
// callers fall back to 1.
func ParseDefaultVolume(output string) (int, error) {
	trimmed := strings.TrimSpace(output)
	digits := volumePattern.FindString(trimmed)
	if digits == "" {
		return 0, fmt.Errorf("cannot parse default volume from %q", trimmed)
	}
	v, err := strconv.Atoi(digits)
	if err != nil || v <= 0 {
		return 0, fmt.Errorf("parsed default volume is invalid: %q", digits)
	}
	return v, nil
}
