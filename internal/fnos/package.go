package fnos

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"docklaunch/internal/domain"
	"docklaunch/internal/icons"
)

// IconSet aliases the shared icon byte-pair type.
type IconSet = icons.IconSet

// PackageSpec describes one fnOS sub-app package to generate.
type PackageSpec struct {
	AppName string
	Title   string
	Desc    string

	// URL is the runtime redirect target; it is also baked into the CGI
	// script as the last-resort fallback when no runtime target file is
	// readable (e.g. data dir wiped).
	URL string

	// TargetFile is the absolute path of the runtime targets/<slug>.url
	// file. When set it is embedded into index.cgi as TARGET_FILE and
	// takes priority over every other lookup.
	TargetFile string

	// OpenType is the desktop entry type: "url" (default) or "iframe".
	OpenType string

	// AllUsers maps to the .url entry's allUsers visibility flag.
	AllUsers bool

	// Icons must carry both sizes as PNG bytes.
	Icons IconSet
}

// uiDir is the desktop entry directory name, matching the manifest's
// desktop_uidir. The official spec puts entry config at app/ui/config.
const uiDir = "ui"

// iconPlaceholder is the entry icon field value. The desktop replaces {0}
// with the size (64 / 256), so both files must exist.
const iconPlaceholder = "images/icon_{0}.png"

// packageDirs is the directory skeleton the official fpk spec requires.
//
// Per developer.fnnas.com "app framework" and the fnpack packaging checks:
// app/{desktop_uidir}/, app/, cmd/, wizard/ must all exist. wizard/ is the
// easiest one to forget: the spec marks it mandatory and an empty dir dies
// in compression, so a valid empty guide file is written explicitly.
var packageDirs = []string{
	"",
	"app",
	filepath.FromSlash("app/" + uiDir),
	filepath.FromSlash("app/" + uiDir + "/images"),
	"cmd",
	"config",
	"wizard",
}

// lifecycleScripts are the no-op hooks besides cmd/main. This sub-app is a
// pure desktop shortcut with no resident process; the files must exist
// because the official spec lists cmd/ as mandatory.
var lifecycleScripts = []string{
	"config_init", "config_callback",
	"install_init", "install_callback",
	"uninstall_init", "uninstall_callback",
	"upgrade_init", "upgrade_callback",
}

// uiEntryKey returns the desktop entry key under .url.
//
// Official convention: the entry ID is the appname plus a stable suffix,
// and must match the manifest's desktop_applaunchname exactly.
func uiEntryKey(appName string) string { return appName + ".main" }

// BuildPackage generates one complete fnOS sub-app package tree at dir.
//
// Layout (aligned with the fpk spec on developer.fnnas.com):
//
//	manifest                 app metadata
//	ICON.PNG / ICON_256.PNG  package icons (64 / 256)
//	cmd/                     lifecycle scripts (main + 8 no-ops)
//	config/privilege         run-as declaration
//	config/resource          resource declaration
//	wizard/config            empty guide ([]), the mandatory dir
//	app/ui/config            desktop entry (.url)
//	app/ui/index.cgi         CGI 302 redirect script
//	app/ui/images/           desktop icons (64 / 256)
func BuildPackage(dir string, spec PackageSpec) error {
	if err := domain.ValidateAppName(spec.AppName); err != nil {
		return err
	}
	if !spec.Icons.Valid() {
		return fmt.Errorf("%w: icon data missing or not PNG", domain.ErrValidation)
	}

	for _, sub := range packageDirs {
		p := filepath.Join(dir, sub)
		if err := os.MkdirAll(p, 0o755); err != nil {
			return fmt.Errorf("fnos: create dir %s: %w", p, err)
		}
	}

	for _, step := range []func() error{
		func() error { return writeManifest(dir, spec) },
		func() error { return writeUIConfig(dir, spec) },
		func() error { return writeIcons(dir, spec.Icons) },
		func() error { return writeLifecycleScripts(dir, spec) },
		func() error { return writeCGIScript(dir, spec) },
		func() error { return writeConfigFiles(dir) },
		func() error { return writeWizard(dir) },
	} {
		if err := step(); err != nil {
			return err
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// manifest
// ---------------------------------------------------------------------------

func writeManifest(dir string, spec PackageSpec) error {
	title := strings.TrimSpace(spec.Title)
	if title == "" {
		title = "桌面应用"
	}
	desc := strings.TrimSpace(spec.Desc)
	if desc == "" {
		desc = fmt.Sprintf("由 Docker 启动台创建的桌面快捷方式，点击图标即可打开「%s」。跳转地址由 Docker 启动台统一管理，修改后自动生效，无需重新安装。", title)
	}

	m := NewManifest(spec.AppName, title, desc)
	m.WithLaunchName(uiEntryKey(spec.AppName))
	m.WithCheckPortDisabled()
	return os.WriteFile(filepath.Join(dir, "manifest"), m.Bytes(), 0o644)
}

// ---------------------------------------------------------------------------
// desktop entry
// ---------------------------------------------------------------------------

// uiEntry is one entry inside .url of app/ui/config.
//
// Strongly typed struct over a plain map: field names are compiler-checked,
// which rules out casing typos such as allUsers vs allusers. Field names
// follow the official entry docs one by one; unused fields are omitted via
// omitempty so no empty string is mistaken for an explicitly declared
// empty protocol.
type uiEntry struct {
	Title     string `json:"title"`
	Icon      string `json:"icon"`
	Type      string `json:"type"`
	Protocol  string `json:"protocol,omitempty"`
	URL       string `json:"url"`
	AllUsers  bool   `json:"allUsers"`
	NoDisplay bool   `json:"noDisplay"`
}

// buildUIEntry constructs the entry this package *should* write. Install
// and staleness checks both go through this single source of truth, so a
// mismatch cannot cause a "config always stale -> reinstall loop".
func buildUIEntry(spec PackageSpec) uiEntry {
	openType := spec.OpenType
	if openType != "iframe" {
		openType = "url"
	}
	return uiEntry{
		Title:     spec.Title,
		Icon:      iconPlaceholder,
		Type:      openType,
		URL:       fmt.Sprintf("/cgi/ThirdParty/%s/index.cgi", spec.AppName),
		AllUsers:  spec.AllUsers,
		NoDisplay: false,
	}
}

// writeUIConfig writes app/ui/config.
func writeUIConfig(dir string, spec PackageSpec) error {
	cfg := map[string]map[string]uiEntry{
		".url": {
			uiEntryKey(spec.AppName): buildUIEntry(spec),
		},
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("fnos: marshal desktop entry: %w", err)
	}
	path := filepath.Join(dir, "app", uiDir, "config")
	return os.WriteFile(path, append(data, '\n'), 0o644)
}

// ---------------------------------------------------------------------------
// icons
// ---------------------------------------------------------------------------

// writeIcons stores ICON.PNG / ICON_256.PNG for the app center card plus
// app/ui/images/icon_{0}.png for the desktop placeholder.
func writeIcons(dir string, set IconSet) error {
	targets := []struct {
		rel  string
		data []byte
	}{
		{"ICON.PNG", set.Small},
		{"ICON_256.PNG", set.Large},
		{"app/" + uiDir + "/images/icon_64.png", set.Small},
		{"app/" + uiDir + "/images/icon_256.png", set.Large},
	}
	for _, t := range targets {
		path := filepath.Join(dir, filepath.FromSlash(t.rel))
		if err := os.WriteFile(path, t.data, 0o644); err != nil {
			return fmt.Errorf("fnos: write icon %s: %w", t.rel, err)
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// lifecycle scripts
// ---------------------------------------------------------------------------

// shortcutMainScript is the sub-app's cmd/main.
//
// Key design: the sub-app has NO resident process - it is a desktop
// shortcut. The app center decides icon visibility from "is the app
// running", so start/stop/status all exit 0 to keep the icon visible.
const shortcutMainScript = `#!/bin/bash
# Generated by Docker Launchpad. Do not edit; reinstalling overwrites.
#
# This application is a desktop shortcut with no resident process.
# start / stop are no-ops that report success; status always reports
# running so the app center keeps the desktop icon visible.
set -u

case "${1:-}" in
  start)
    exit 0
    ;;
  stop)
    exit 0
    ;;
  status)
    # 0 = running
    exit 0
    ;;
  *)
    echo "unknown control command: ${1:-<empty>}" >&2
    exit 1
    ;;
esac
`

// noopScript is the shared no-op lifecycle hook body.
const noopScript = "#!/bin/bash\n" +
	"# Generated by DockLaunch - this stage needs no extra handling.\n" +
	"exit 0\n"

// writeLifecycleScripts writes cmd/main plus the eight no-op hooks.
func writeLifecycleScripts(dir string, spec PackageSpec) error {
	if err := writeExecutable(filepath.Join(dir, "cmd", "main"), shortcutMainScript); err != nil {
		return err
	}
	for _, name := range lifecycleScripts {
		if err := writeExecutable(filepath.Join(dir, "cmd", name), noopScript); err != nil {
			return err
		}
	}
	return nil
}

// writeCGIScript writes app/ui/index.cgi, the only outbound door of a
// URL-type shortcut (see cgi.go for the anti-500 design).
func writeCGIScript(dir string, spec PackageSpec) error {
	target := sanitizeTarget(domain.SanitizeURL(strings.TrimSpace(spec.URL)))
	slug := domain.SlugOf(spec.AppName)
	script := buildCGIScript(slug, target, spec.TargetFile, redirectPage(target))
	path := filepath.Join(dir, "app", uiDir, "index.cgi")
	return writeExecutable(path, script)
}

// ---------------------------------------------------------------------------
// config / wizard
// ---------------------------------------------------------------------------

// writeConfigFiles generates config/privilege and config/resource.
//
// About run-as: the official spec defaults to a dedicated package user,
// but managed sub-app names (domain.AppPrefix + slug) contain dots and
// Linux useradd refuses dot-names, which would abort the whole install.
// The CGI also runs under the web server's identity, so root is declared
// explicitly, with the reason written here for future audits.
func writeConfigFiles(dir string) error {
	privilege := []byte("{\n  \"defaults\": {\n    \"run-as\": \"root\"\n  }\n}\n")
	if err := os.WriteFile(filepath.Join(dir, "config", "privilege"), privilege, 0o644); err != nil {
		return err
	}
	// The sub-app requests no shared dirs, no port forwarding, nothing.
	resource := []byte("{}\n")
	return os.WriteFile(filepath.Join(dir, "config", "resource"), resource, 0o644)
}

// writeWizard writes an empty guide.
//
// wizard/ is mandatory per the official spec; an empty directory dies in
// compression/copy, so a valid empty guide file ([] = no user steps) keeps
// the dir non-empty and structurally valid.
func writeWizard(dir string) error {
	return os.WriteFile(filepath.Join(dir, "wizard", "config"), []byte("[]\n"), 0o644)
}

// writeExecutable writes content and re-chmods.
//
// Some filesystems (mounted NTFS, tmpfs) ignore WriteFile's permission
// bits, so an explicit Chmod follows; permission errors are tolerated
// only when the OS forbids chmod at all.
func writeExecutable(path, content string) error {
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		return err
	}
	if err := os.Chmod(path, 0o755); err != nil && !errors.Is(err, os.ErrPermission) {
		return err
	}
	return nil
}
