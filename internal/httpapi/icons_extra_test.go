package httpapi

import (
	"bytes"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"docklaunch/internal/discovery"
	"docklaunch/internal/domain"
	"docklaunch/internal/icons"
	"docklaunch/internal/store"
)

func pngFromImage(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

// TestServiceIconInputsLocalURL verifies the icon inputs carry the real
// target URL (joined from settings + override) and the loopback probe URL.
func TestServiceIconInputsLocalURL(t *testing.T) {
	d := &mockDiscovery{containers: []discovery.Container{composeContainer()}}
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatalf("store: %v", err)
	}
	if err := st.SetSettings(domain.Settings{HostIP: "192.168.1.20", DefaultMode: domain.ModeIP}); err != nil {
		t.Fatalf("settings: %v", err)
	}
	server := &Server{deps: Deps{Store: st, Discovery: d, Icons: icons.New(dir, icons.Options{AllowRemote: false})}}
	in := server.serviceIconInputs(domain.ComposeKey("media", "jellyfin"))
	if in.Image == "" {
		t.Fatal("image empty")
	}
	if !in.Running {
		t.Error("running flag should be true for a running container")
	}
	if !strings.Contains(in.TargetURL, "192.168.1.20") {
		t.Errorf("targetURL = %q, want the configured host; set settings first", in.TargetURL)
	}
	if !strings.HasPrefix(in.LocalURL, "http://127.0.0.1:") {
		t.Errorf("localURL = %q, want loopback probe", in.LocalURL)
	}
}

// TestIconGetResetsStaleLegacyCache: a cache without a .meta marker
// (no .meta marker) is re-resolved instead of served forever.
func TestIconGetResetsStaleLegacyCache(t *testing.T) {
	d := &mockDiscovery{containers: []discovery.Container{composeContainer()}}
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatalf("store: %v", err)
	}
	pipe := icons.New(dir, icons.Options{AllowRemote: false, Now: func() time.Time { return time.Unix(1000, 0) }})
	key := domain.ComposeKey("media", "jellyfin")
	id := IconIDForService(key)
	if err := pipe.SaveWithSource(id, icons.FromText("Jellyfin", ""), "text"); err != nil {
		t.Fatalf("save: %v", err)
	}
	if err := os.Remove(filepath.Join(pipe.IconsDir(), id+".meta")); err != nil {
		t.Fatalf("remove meta: %v", err)
	}
	fake := &FakeDesktopManager{}
	handler := New(Deps{Store: st, Discovery: d, Icons: pipe, Fnos: fake, Version: "test", Now: func() time.Time { return time.Unix(5000, 0) }})
	rec := doJSON(t, handler, "GET", "/api/services/"+string(key)+"/icon?size=64", nil)
	if rec.Code != 200 {
		t.Fatalf("icon get = %d", rec.Code)
	}
	if _, hasMeta := pipe.Source(id); !hasMeta {
		t.Fatal("stale cache was not re-saved with a meta marker")
	}
}

// TestIconsClearAutoKeepsUploads: clear-auto removes text tiles but
// keeps user uploads.
func TestIconsClearAutoKeepsUploads(t *testing.T) {
	dir := t.TempDir()
	pipe := icons.New(dir, icons.Options{AllowRemote: false})
	set, err := icons.FromUpload(pngFromImage(t, image.NewRGBA(image.Rect(0, 0, 8, 8))))
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	if err := pipe.SaveWithSource("user-upload", set, "upload"); err != nil {
		t.Fatalf("save upload: %v", err)
	}
	if err := pipe.SaveWithSource("auto-text", icons.FromText("X", ""), "text"); err != nil {
		t.Fatalf("save text: %v", err)
	}
	removed, err := pipe.ClearAuto()
	if err != nil {
		t.Fatalf("clear: %v", err)
	}
	if removed != 1 {
		t.Fatalf("removed = %d, want 1", removed)
	}
	if _, ok := pipe.Get("user-upload", 64); !ok {
		t.Error("upload was removed")
	}
	if _, ok := pipe.Get("auto-text", 64); ok {
		t.Error("text tile survived clear")
	}
}

// TestIconsClearAutoEndpoint exercises the HTTP route.
func TestIconsClearAutoEndpoint(t *testing.T) {
	handler, _, _, _ := newTestServer(t, &mockDiscovery{})
	rec := doJSON(t, handler, "POST", "/api/icons/clear-auto", nil)
	if rec.Code != 200 {
		t.Fatalf("clear-auto = %d %s", rec.Code, rec.Body.String())
	}
}

// TestCreateShortcutInheritsDefaults: a create request without
// all_users / open_type inherits the per-service override first, then
// the global settings - never a silent false/url.
func TestCreateShortcutInheritsDefaults(t *testing.T) {
	d := &mockDiscovery{containers: []discovery.Container{composeContainer()}}
	handler, st, fake, _ := newTestServer(t, d)
	_ = doJSON(t, handler, "PUT", "/api/settings", map[string]any{
		"host_ip":           "192.168.1.20",
		"default_open_type": "iframe",
		"default_all_users": true,
	})
	// Per-service override pins allUsers=false.
	_ = doJSON(t, handler, "PUT", "/api/services/"+string(domain.ComposeKey("media", "jellyfin")), map[string]any{"all_users": false})
	rec := doJSON(t, handler, "POST", "/api/desktop", map[string]any{"key": string(domain.ComposeKey("media", "jellyfin"))})
	if rec.Code != 200 {
		t.Fatalf("create = %d %s", rec.Code, rec.Body.String())
	}
	if len(fake.deployCalls) != 1 {
		t.Fatalf("deploy calls = %d", len(fake.deployCalls))
	}
	req := fake.deployCalls[0]
	if req.AllUsers != false {
		t.Errorf("allUsers = %v, want override false (not global true)", req.AllUsers)
	}
	if req.OpenType != "iframe" {
		t.Errorf("openType = %q, want global iframe", req.OpenType)
	}
	// Without an override, the global values win.
	st.DeleteOverride(domain.ComposeKey("media", "jellyfin"))
	fake.deployCalls = nil
	rec = doJSON(t, handler, "POST", "/api/desktop", map[string]any{"key": string(domain.ComposeKey("media", "jellyfin"))})
	if rec.Code != 200 {
		t.Fatalf("second create = %d", rec.Code)
	}
	req = fake.deployCalls[0]
	if req.AllUsers != true {
		t.Errorf("allUsers = %v, want global true", req.AllUsers)
	}
	// An explicit request value still wins over everything.
	fake.deployCalls = nil
	rec = doJSON(t, handler, "POST", "/api/desktop", map[string]any{"key": string(domain.ComposeKey("media", "jellyfin")), "all_users": false})
	if rec.Code != 200 {
		t.Fatalf("third create = %d", rec.Code)
	}
	if fake.deployCalls[0].AllUsers != false {
		t.Errorf("explicit all_users=false overridden: %v", fake.deployCalls[0].AllUsers)
	}
}
