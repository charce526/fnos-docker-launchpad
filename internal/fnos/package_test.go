package fnos

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"docklaunch/internal/domain"
)

// testIconSet builds two PNGs via image/png so Valid() passes.
func testIconSet(t *testing.T) IconSet {
	t.Helper()
	makePNG := func(size int) []byte {
		img := image.NewRGBA(image.Rect(0, 0, size, size))
		for y := 0; y < size; y++ {
			for x := 0; x < size; x++ {
				img.Set(x, y, color.RGBA{R: uint8(x % 256), G: uint8(y % 256), B: 128, A: 255})
			}
		}
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			t.Fatalf("png.Encode: %v", err)
		}
		return buf.Bytes()
	}
	return IconSet{Small: makePNG(64), Large: makePNG(256)}
}

// buildTestPackage assembles a valid spec and builds into t.TempDir().
func buildTestPackage(t *testing.T, mutate func(*PackageSpec)) (string, PackageSpec) {
	t.Helper()
	spec := PackageSpec{
		AppName:  domain.AppName("jellyfin-abc123"),
		Title:    "Jellyfin",
		Desc:     "Media server shortcut",
		URL:      "http://192.168.1.10:8096",
		OpenType: "url",
		AllUsers: false,
		Icons:    testIconSet(t),
	}
	if mutate != nil {
		mutate(&spec)
	}
	dir := t.TempDir()
	if err := BuildPackage(dir, spec); err != nil {
		t.Fatalf("BuildPackage: %v", err)
	}
	return dir, spec
}

func assertNoCR(t *testing.T, data []byte, name string) {
	t.Helper()
	if bytes.IndexByte(data, '\r') >= 0 {
		t.Errorf("%s contains CR bytes; LF endings required", name)
	}
}

func TestBuildPackageTree(t *testing.T) {
	dir, spec := buildTestPackage(t, nil)

	// manifest: key fields + LF only
	manifest, err := os.ReadFile(filepath.Join(dir, "manifest"))
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	assertNoCR(t, manifest, "manifest")
	ms := string(manifest)
	if !strings.Contains(ms, "appname = fdl.jellyfin-abc123") {
		t.Errorf("manifest missing appname line:\n%s", ms)
	}
	if !strings.Contains(ms, "platform = "+desktopPlatform(runtime.GOARCH)+"\n") {
		t.Errorf("manifest platform does not match %s: %s", runtime.GOARCH, ms)
	}
	if !strings.Contains(ms, "desktop_applaunchname = fdl.jellyfin-abc123.main") {
		t.Errorf("manifest missing desktop_applaunchname")
	}
	if !strings.Contains(ms, "checkport = false") {
		t.Errorf("manifest missing checkport = false")
	}

	// app/ui/config: JSON with .url.<app>.main
	cfgData, err := os.ReadFile(filepath.Join(dir, "app", "ui", "config"))
	if err != nil {
		t.Fatalf("read ui config: %v", err)
	}
	assertNoCR(t, cfgData, "app/ui/config")
	var cfg map[string]map[string]map[string]any
	if err := json.Unmarshal(cfgData, &cfg); err != nil {
		t.Fatalf("ui config is not JSON: %v\n%s", err, cfgData)
	}
	urlMap, ok := cfg[".url"]
	if !ok {
		t.Fatalf("ui config has no .url section:\n%s", cfgData)
	}
	entryRaw, ok := urlMap["fdl.jellyfin-abc123.main"]
	if !ok {
		t.Fatalf("ui config has no entry key fdl.jellyfin-abc123.main:\n%s", cfgData)
	}
	if entryRaw["type"] != "url" {
		t.Errorf("entry type = %v, want url", entryRaw["type"])
	}
	if entryRaw["allUsers"] != false {
		t.Errorf("entry allUsers = %v, want false", entryRaw["allUsers"])
	}
	if entryRaw["icon"] != "images/icon_{0}.png" {
		t.Errorf("entry icon = %v, want images/icon_{0}.png", entryRaw["icon"])
	}

	// index.cgi: header contract
	cgi, err := os.ReadFile(filepath.Join(dir, "app", "ui", "index.cgi"))
	if err != nil {
		t.Fatalf("read index.cgi: %v", err)
	}
	assertNoCR(t, cgi, "index.cgi")
	cgiStr := string(cgi)
	if !strings.HasPrefix(cgiStr, "#!/bin/bash") {
		t.Errorf("index.cgi must start with shebang, got: %q", cgiStr[:20])
	}
	for _, want := range []string{
		"Status: 302 Found",
		"Cache-Control: no-store",
		"http://192.168.1.10:8096",
		"DOCKLAUNCH_CGI_FALLBACK",
	} {
		if !strings.Contains(cgiStr, want) {
			t.Errorf("index.cgi missing %q", want)
		}
	}
	if !strings.Contains(cgiStr, "data/targets/jellyfin-abc123.url") {
		t.Errorf("index.cgi missing runtime target path for slug")
	}
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(filepath.Join(dir, "app", "ui", "index.cgi"))
		if err != nil {
			t.Fatalf("stat index.cgi: %v", err)
		}
		if fi.Mode().Perm() != 0o755 {
			t.Errorf("index.cgi mode = %v, want 0755", fi.Mode().Perm())
		}
	}

	// cmd/main + 8 lifecycle scripts
	scripts := append([]string{"main"}, lifecycleScripts...)
	for _, name := range scripts {
		data, err := os.ReadFile(filepath.Join(dir, "cmd", name))
		if err != nil {
			t.Fatalf("read cmd/%s: %v", name, err)
		}
		if !bytes.HasPrefix(data, []byte("#!/bin/bash")) {
			t.Errorf("cmd/%s must start with #!/bin/bash", name)
		}
		assertNoCR(t, data, "cmd/"+name)
	}

	// icons: exact bytes passed through
	small, err := os.ReadFile(filepath.Join(dir, "ICON.PNG"))
	if err != nil {
		t.Fatalf("read ICON.PNG: %v", err)
	}
	large, err := os.ReadFile(filepath.Join(dir, "ICON_256.PNG"))
	if err != nil {
		t.Fatalf("read ICON_256.PNG: %v", err)
	}
	if !bytes.Equal(small, spec.Icons.Small) {
		t.Errorf("ICON.PNG bytes differ from spec")
	}
	if !bytes.Equal(large, spec.Icons.Large) {
		t.Errorf("ICON_256.PNG bytes differ from spec")
	}
	for _, rel := range []string{"app/ui/images/icon_64.png", "app/ui/images/icon_256.png"} {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(rel))); err != nil {
			t.Errorf("missing %s: %v", rel, err)
		}
	}

	// config/privilege + config/resource + wizard/config
	priv, err := os.ReadFile(filepath.Join(dir, "config", "privilege"))
	if err != nil {
		t.Fatalf("read privilege: %v", err)
	}
	assertNoCR(t, priv, "config/privilege")
	if !strings.Contains(string(priv), "\"run-as\": \"root\"") {
		t.Errorf("privilege missing run-as root:\n%s", priv)
	}
	res, err := os.ReadFile(filepath.Join(dir, "config", "resource"))
	if err != nil {
		t.Fatalf("read resource: %v", err)
	}
	if string(res) != "{}\n" {
		t.Errorf("resource = %q, want {}\n", res)
	}
	wizard, err := os.ReadFile(filepath.Join(dir, "wizard", "config"))
	if err != nil {
		t.Fatalf("read wizard: %v", err)
	}
	if string(wizard) != "[]\n" {
		t.Errorf("wizard config = %q, want []\n", wizard)
	}
}

func TestDesktopPlatform(t *testing.T) {
	for arch, want := range map[string]string{"amd64": "x86", "arm64": "arm"} {
		if got := desktopPlatform(arch); got != want {
			t.Errorf("desktopPlatform(%q) = %q, want %q", arch, got, want)
		}
	}
}

// TestBuildPackageDefaultDesc checks the generated desc when the caller
// supplies none: it must name the current product and explain the redirect
// behavior; the legacy product wording must not come back.
func TestBuildPackageDefaultDesc(t *testing.T) {
	dir, _ := buildTestPackage(t, func(spec *PackageSpec) { spec.Desc = "" })
	manifest, err := os.ReadFile(filepath.Join(dir, "manifest"))
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	ms := string(manifest)
	if !strings.Contains(ms, "由 Docker 启动台创建的桌面快捷方式") {
		t.Errorf("manifest desc missing new default wording:\n%s", ms)
	}
	if strings.Contains(ms, "DockLaunch 生成的桌面入口") {
		t.Errorf("manifest desc still carries legacy wording:\n%s", ms)
	}
	if !strings.Contains(ms, "Jellyfin") {
		t.Errorf("manifest desc missing the shortcut title:\n%s", ms)
	}
}

func TestBuildPackageIframeOpenType(t *testing.T) {
	_, _ = buildTestPackage(t, func(spec *PackageSpec) {
		spec.OpenType = "iframe"
	})
}

func TestBuildPackageRejectsInvalidAppName(t *testing.T) {
	cases := []struct {
		name    string
		appName string
	}{
		{"not prefixed", "jellyfin-abc123"},
		{"bad slug chars", domain.AppName("Jellyfin!")},
		{"empty slug", "fnos-docker-launchpad."},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			spec := PackageSpec{AppName: tc.appName, Icons: testIconSet(t)}
			if err := BuildPackage(t.TempDir(), spec); err == nil {
				t.Errorf("BuildPackage(%q) succeeded, want validation error", tc.appName)
			}
		})
	}
}

func TestBuildPackageRejectsInvalidIcons(t *testing.T) {
	spec := PackageSpec{AppName: domain.AppName("jellyfin-abc123"), Icons: IconSet{}}
	if err := BuildPackage(t.TempDir(), spec); err == nil {
		t.Errorf("BuildPackage with empty icons succeeded, want error")
	}
}

func TestCGIScriptQuotesTargetWithSingleQuotes(t *testing.T) {
	spec := PackageSpec{
		AppName: domain.AppName("quote-test-000001"),
		URL:     "http://host/path?x='quoted'",
		Icons:   testIconSet(t),
	}
	dir := t.TempDir()
	if err := BuildPackage(dir, spec); err != nil {
		t.Fatalf("BuildPackage: %v", err)
	}
	cgi, err := os.ReadFile(filepath.Join(dir, "app", "ui", "index.cgi"))
	if err != nil {
		t.Fatalf("read index.cgi: %v", err)
	}
	// Shell-quoted embedding must survive single quotes in the URL.
	if !strings.Contains(string(cgi), "'\\''") {
		t.Errorf("index.cgi does not shell-escape single quotes:\n%s", cgi)
	}
}

func TestUIEntryHasNoGatewayFields(t *testing.T) {
	dir, spec := buildTestPackage(t, nil)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	data, err := os.ReadFile(filepath.Join(dir, "app", "ui", "config"))
	if err != nil {
		t.Fatalf("read ui config: %v", err)
	}
	var raw map[string]map[string]map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	entry := raw[".url"][uiEntryKey(spec.AppName)]
	if entry == nil {
		t.Fatal("entry missing")
	}
	for _, banned := range []string{"gatewayPrefix", "gatewaySocket"} {
		if _, present := entry[banned]; present {
			t.Errorf("sub-app entry must not declare %s (no resident process behind it)", banned)
		}
	}
	if entry["url"] != "/cgi/ThirdParty/"+spec.AppName+"/index.cgi" {
		t.Errorf("entry url = %v", entry["url"])
	}
}

func TestCGIPrefersBakedTargetFile(t *testing.T) {
	dir, spec := buildTestPackage(t, func(s *PackageSpec) {
		s.TargetFile = "/var/apps/docklaunch/var/data/targets/jellyfin-abc123.url"
	})
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	cgi, err := os.ReadFile(filepath.Join(dir, "app", "ui", "index.cgi"))
	if err != nil {
		t.Fatalf("read index.cgi: %v", err)
	}
	script := string(cgi)
	quoted := "'/var/apps/docklaunch/var/data/targets/jellyfin-abc123.url'"
	if !strings.Contains(script, "TARGET_FILE="+quoted) {
		t.Errorf("index.cgi missing baked TARGET_FILE assignment")
	}
	tfIdx := strings.Index(script, "${TARGET_FILE:-}")
	pkgIdx := strings.Index(script, "${TRIM_PKGVAR:-}")
	if tfIdx < 0 || pkgIdx < 0 {
		t.Fatalf("missing blocks: tf=%d pkg=%d", tfIdx, pkgIdx)
	}
	if tfIdx > pkgIdx {
		t.Errorf("TARGET_FILE check must run before the TRIM_PKGVAR guess")
	}
	if !strings.Contains(script, "http://192.168.1.10:8096") {
		t.Errorf("baked fallback URL missing")
	}
	_ = spec
}
