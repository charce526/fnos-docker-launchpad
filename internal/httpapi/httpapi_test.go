package httpapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"docklaunch/internal/discovery"
	"docklaunch/internal/domain"
	"docklaunch/internal/icons"
	"docklaunch/internal/store"
)

// FakeDesktopManager records every call for assertions.
type FakeDesktopManager struct {
	deployCalls  []FnosDeployRequest
	updateCalls  []FnosDeployRequest
	removedSlugs []string
	record       domain.ShortcutRecord
	deployErr    error
}

func (f *FakeDesktopManager) Deploy(req FnosDeployRequest) (domain.ShortcutRecord, error) {
	f.deployCalls = append(f.deployCalls, req)
	if f.deployErr != nil {
		return domain.ShortcutRecord{}, f.deployErr
	}
	rec := f.record
	rec.Key = req.Key
	rec.Slug = req.Slug
	rec.AppName = domain.AppName(req.Slug)
	rec.DisplayName = req.DisplayName
	rec.URL = req.URL
	rec.OpenType = req.OpenType
	rec.AllUsers = req.AllUsers
	rec.IconID = req.IconID
	return rec, nil
}

func (f *FakeDesktopManager) Update(record domain.ShortcutRecord, req FnosDeployRequest) (domain.ShortcutRecord, error) {
	f.updateCalls = append(f.updateCalls, req)
	updated := record
	updated.DisplayName = req.DisplayName
	updated.URL = req.URL
	updated.OpenType = req.OpenType
	updated.AllUsers = req.AllUsers
	updated.IconID = req.IconID
	return updated, nil
}

func (f *FakeDesktopManager) Remove(slug string) error {
	f.removedSlugs = append(f.removedSlugs, slug)
	return nil
}

func (f *FakeDesktopManager) Reconcile(records []domain.ShortcutRecord, isSourceAlive func(domain.ServiceKey) bool, desiredURL func(domain.ServiceKey) string) []FnosStatusReport {
	reports := make([]FnosStatusReport, 0, len(records))
	for _, rec := range records {
		status := domain.DesktopOK
		if !isSourceAlive(rec.Key) {
			status = domain.DesktopSourceMissing
		} else if rec.Key != "" {
			if desired := desiredURL(rec.Key); desired != "" && desired != rec.URL {
				status = domain.DesktopOutOfSync
			}
		}
		reports = append(reports, FnosStatusReport{Record: rec, Status: status, DesiredURL: desiredURL(rec.Key)})
	}
	return reports
}

// mockDiscovery is a canned ServiceDiscoverer for tests.
type mockDiscovery struct {
	inspectInfo *discovery.InspectInfo
	containers  []discovery.Container
	listErr     error
}

func (m *mockDiscovery) List() ([]discovery.Container, error) {
	if m.listErr != nil {
		return nil, m.listErr
	}
	return m.containers, nil
}

func (m *mockDiscovery) Inspect(id string) (*discovery.InspectInfo, error) {
	if m.inspectInfo != nil {
		return m.inspectInfo, nil
	}
	return nil, fmt.Errorf("not found")
}

func (m *mockDiscovery) Available() bool { return true }

func newTestServer(t *testing.T, d *mockDiscovery) (http.Handler, *store.Store, *FakeDesktopManager, string) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatalf("store open: %v", err)
	}
	fake := &FakeDesktopManager{}
	var disc ServiceDiscoverer
	if d != nil {
		disc = d
	}
	pipe := icons.New(dir, icons.Options{Fetch: func(string) ([]byte, error) {
		return nil, fmt.Errorf("test icon source unavailable")
	}})
	handler := New(Deps{Store: st, Discovery: disc, Icons: pipe, Fnos: fake, Version: "test-1.0"})
	return handler, st, fake, dir
}

func doJSON(t *testing.T, handler http.Handler, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		reader = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, path, reader)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func decodeBody(t *testing.T, rec *httptest.ResponseRecorder, v any) {
	t.Helper()
	if err := json.Unmarshal(rec.Body.Bytes(), v); err != nil {
		t.Fatalf("decode response %q: %v", rec.Body.String(), err)
	}
}

func TestHealth(t *testing.T) {
	handler, _, _, _ := newTestServer(t, nil)
	rec := doJSON(t, handler, "GET", "/api/health", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var body struct {
		Status  string `json:"status"`
		Version string `json:"version"`
	}
	decodeBody(t, rec, &body)
	if body.Status != "ok" || body.Version != "test-1.0" {
		t.Fatalf("body = %+v", body)
	}
}

func TestSettingsDefaultsAndPut(t *testing.T) {
	handler, _, _, _ := newTestServer(t, nil)
	rec := doJSON(t, handler, "GET", "/api/settings", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET status = %d", rec.Code)
	}
	var got struct {
		Settings domain.Settings `json:"settings"`
	}
	decodeBody(t, rec, &got)
	if got.Settings.DefaultMode != domain.ModeIP {
		t.Fatalf("default mode = %q, want ip", got.Settings.DefaultMode)
	}
	if !got.Settings.AutoFollowPort {
		t.Fatal("default auto_follow_port should be true")
	}
	rec = doJSON(t, handler, "PUT", "/api/settings", map[string]any{"host_ip": "192.168.1.20", "default_mode": "ip"})
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT status = %d: %s", rec.Code, rec.Body.String())
	}
	decodeBody(t, rec, &got)
	if got.Settings.HostIP != "192.168.1.20" {
		t.Fatalf("host_ip = %q", got.Settings.HostIP)
	}
	rec = doJSON(t, handler, "GET", "/api/settings", nil)
	decodeBody(t, rec, &got)
	if got.Settings.HostIP != "192.168.1.20" {
		t.Fatalf("GET after PUT host_ip = %q", got.Settings.HostIP)
	}
}

func composeContainer() discovery.Container {
	return discovery.Container{
		ID:     "abc123",
		Names:  []string{"/jellyfin"},
		Image:  "jellyfin/jellyfin:latest",
		State:  "running",
		Status: "Up 2 hours",
		Labels: map[string]string{"com.docker.compose.project": "media", "com.docker.compose.service": "jellyfin"},
		Ports:  []discovery.PortMapping{{IP: "0.0.0.0", PrivatePort: 8096, PublicPort: 8096, Type: "tcp"}},
	}
}

func TestListServices(t *testing.T) {
	d := &mockDiscovery{containers: []discovery.Container{composeContainer()}}
	handler, _, _, _ := newTestServer(t, d)
	_ = doJSON(t, handler, "PUT", "/api/settings", map[string]any{"host_ip": "192.168.1.20"})
	rec := doJSON(t, handler, "GET", "/api/services", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Services []domain.ServiceView `json:"services"`
	}
	decodeBody(t, rec, &body)
	if len(body.Services) != 1 {
		t.Fatalf("want 1 service, got %d", len(body.Services))
	}
	svc := body.Services[0]
	if svc.Key != domain.ComposeKey("media", "jellyfin") {
		t.Fatalf("key = %q", svc.Key)
	}
	if svc.URL != "http://192.168.1.20:8096/" {
		t.Fatalf("url = %q", svc.URL)
	}
}

func TestPutServiceOverridePersistsAndAffectsURL(t *testing.T) {
	d := &mockDiscovery{containers: []discovery.Container{composeContainer()}}
	handler, _, _, dir := newTestServer(t, d)
	_ = doJSON(t, handler, "PUT", "/api/settings", map[string]any{"host_ip": "192.168.1.20"})
	key := string(domain.ComposeKey("media", "jellyfin"))
	rec := doJSON(t, handler, "PUT", "/api/services/"+key, map[string]any{"port": 9090})
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT status = %d: %s", rec.Code, rec.Body.String())
	}
	st2, err := store.Open(dir)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	ov, ok := st2.Override(domain.ComposeKey("media", "jellyfin"))
	if !ok || ov.Port != 9090 {
		t.Fatalf("override not persisted: %+v ok=%v", ov, ok)
	}
	rec = doJSON(t, handler, "GET", "/api/services", nil)
	var body struct {
		Services []domain.ServiceView `json:"services"`
	}
	decodeBody(t, rec, &body)
	if len(body.Services) != 1 || body.Services[0].URL != "http://192.168.1.20:9090/" {
		t.Fatalf("url not updated: %+v", body.Services)
	}
}

func TestCreateShortcutAndTargetFile(t *testing.T) {
	d := &mockDiscovery{containers: []discovery.Container{composeContainer()}}
	handler, st, fake, dir := newTestServer(t, d)
	_ = doJSON(t, handler, "PUT", "/api/settings", map[string]any{"host_ip": "192.168.1.20"})
	rec := doJSON(t, handler, "POST", "/api/desktop", map[string]any{"key": string(domain.ComposeKey("media", "jellyfin")), "display_name": "Jellyfin"})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if len(fake.deployCalls) != 1 {
		t.Fatalf("deploy calls = %d", len(fake.deployCalls))
	}
	req := fake.deployCalls[0]
	if req.Slug == "" {
		t.Fatal("derived slug is empty")
	}
	if req.URL != "http://192.168.1.20:8096/" {
		t.Fatalf("deploy url = %q", req.URL)
	}
	gotRec, ok := st.Shortcut(req.Slug)
	if !ok || gotRec.DisplayName != "Jellyfin" {
		t.Fatalf("shortcut missing: %+v ok=%v", gotRec, ok)
	}
	data, err := os.ReadFile(filepath.Join(dir, "targets", req.Slug+".url"))
	if err != nil {
		t.Fatalf("target file: %v", err)
	}
	if !strings.HasSuffix(string(data), "\n") {
		t.Fatalf("target content = %q, want trailing newline", string(data))
	}
	if strings.TrimSpace(string(data)) != "http://192.168.1.20:8096/" {
		t.Fatalf("target content = %q", string(data))
	}
}

func TestDeleteShortcut(t *testing.T) {
	d := &mockDiscovery{containers: []discovery.Container{composeContainer()}}
	handler, st, fake, dir := newTestServer(t, d)
	_ = doJSON(t, handler, "PUT", "/api/settings", map[string]any{"host_ip": "192.168.1.20"})
	createRec := doJSON(t, handler, "POST", "/api/desktop", map[string]any{"key": string(domain.ComposeKey("media", "jellyfin"))})
	var created struct {
		Shortcut domain.ShortcutRecord `json:"shortcut"`
	}
	decodeBody(t, createRec, &created)
	slug := created.Shortcut.Slug
	rec := doJSON(t, handler, "DELETE", "/api/desktop/"+slug, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE status = %d: %s", rec.Code, rec.Body.String())
	}
	if len(fake.removedSlugs) != 1 || fake.removedSlugs[0] != slug {
		t.Fatalf("remove calls = %v", fake.removedSlugs)
	}
	if _, ok := st.Shortcut(slug); ok {
		t.Fatal("record should be gone")
	}
	if _, err := os.Stat(filepath.Join(dir, "targets", slug+".url")); !os.IsNotExist(err) {
		t.Fatal("target file should be gone")
	}
}

func TestGoRedirect(t *testing.T) {
	d := &mockDiscovery{containers: []discovery.Container{composeContainer()}}
	handler, _, _, _ := newTestServer(t, d)
	_ = doJSON(t, handler, "PUT", "/api/settings", map[string]any{"host_ip": "192.168.1.20"})
	createRec := doJSON(t, handler, "POST", "/api/desktop", map[string]any{"key": string(domain.ComposeKey("media", "jellyfin"))})
	var created struct {
		Shortcut domain.ShortcutRecord `json:"shortcut"`
	}
	decodeBody(t, createRec, &created)
	slug := created.Shortcut.Slug
	req := httptest.NewRequest("GET", "/go/"+slug, nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusFound {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if loc := rec.Header().Get("Location"); loc != "http://192.168.1.20:8096/" {
		t.Fatalf("Location = %q", loc)
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("Cache-Control = %q", rec.Header().Get("Cache-Control"))
	}
	req = httptest.NewRequest("GET", "/go/unknown-slug", nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown slug status = %d", rec.Code)
	}
}

func TestGoRedirectFollowsNewSettings(t *testing.T) {
	d := &mockDiscovery{containers: []discovery.Container{composeContainer()}}
	handler, _, _, _ := newTestServer(t, d)
	_ = doJSON(t, handler, "PUT", "/api/settings", map[string]any{"host_ip": "192.168.1.20"})
	createRec := doJSON(t, handler, "POST", "/api/desktop", map[string]any{"key": string(domain.ComposeKey("media", "jellyfin"))})
	var created struct {
		Shortcut domain.ShortcutRecord `json:"shortcut"`
	}
	decodeBody(t, createRec, &created)
	_ = doJSON(t, handler, "PUT", "/api/settings", map[string]any{"host_ip": "10.0.0.99"})
	req := httptest.NewRequest("GET", "/go/"+created.Shortcut.Slug, nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusFound {
		t.Fatalf("status = %d", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "http://10.0.0.99:8096/" {
		t.Fatalf("Location = %q, want new host", loc)
	}
}

func TestIconUnknown(t *testing.T) {
	handler, _, _, _ := newTestServer(t, nil)
	rec := doJSON(t, handler, "GET", "/api/icons/does-not-exist", nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d", rec.Code)
	}
}

func TestCompatPrefix(t *testing.T) {
	handler, _, _, _ := newTestServer(t, nil)
	rec := doJSON(t, handler, "GET", "/app/fnos-docker-launchpad/api/health", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	rec = doJSON(t, handler, "GET", "/app/fnos-docker-launchpad/api/settings", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("settings via prefix status = %d", rec.Code)
	}
}

func TestListServicesWithoutDockerReturnsEmptyArray(t *testing.T) {
	handler, _, _, _ := newTestServer(t, nil)
	rec := doJSON(t, handler, "GET", "/api/services", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"services":[]`) {
		t.Fatalf("expected an empty service array, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestGatewayServesVersionedFrontendModules(t *testing.T) {
	handler, _, _, _ := newTestServer(t, nil)
	const prefix = "/app/fnos-docker-launchpad"
	page := doJSON(t, handler, "GET", prefix, nil)
	entry := regexp.MustCompile(`"(assets/[a-f0-9]{24}/)app\.js"`).FindStringSubmatch(page.Body.String())
	if page.Code != http.StatusOK || len(entry) != 2 {
		t.Fatalf("gateway entry has no versioned script: status %d", page.Code)
	}
	for _, path := range []string{"app.js", "api.js", "views/desktop.js", "views/settings.js"} {
		rec := doJSON(t, handler, "GET", prefix+"/"+entry[1]+path, nil)
		if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/javascript") {
			t.Errorf("%s: status %d, content type %q", path, rec.Code, rec.Header().Get("Content-Type"))
		}
	}
}

func TestGoRedirectSanitizesControlChars(t *testing.T) {
	handler, st, _, _ := newTestServer(t, nil)
	_, err := st.UpsertShortcut(domain.ShortcutRecord{Slug: "bad-url", DisplayName: "Bad", URL: "http://10.0.0.1:9/x"})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}
	if err := st.WriteTarget("bad-url", "http://10.0.0.1:9/x\nEvil"); err != nil {
		t.Fatalf("seed target: %v", err)
	}
	req := httptest.NewRequest("GET", "/go/bad-url", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusFound && rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d", rec.Code)
	}
	if loc := rec.Header().Get("Location"); strings.ContainsAny(loc, "\n\r") {
		t.Fatalf("Location contains control chars: %q", loc)
	}
}

func TestDetectIP(t *testing.T) {
	handler, _, _, _ := newTestServer(t, nil)
	rec := doJSON(t, handler, "GET", "/api/network/detect-ip", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var body struct {
		IPs []string `json:"ips"`
	}
	decodeBody(t, rec, &body)
	if body.IPs == nil {
		t.Fatal("ips should be a non-nil array")
	}
}

func TestDesktopListAndReconcile(t *testing.T) {
	d := &mockDiscovery{containers: []discovery.Container{composeContainer()}}
	handler, _, _, _ := newTestServer(t, d)
	_ = doJSON(t, handler, "PUT", "/api/settings", map[string]any{"host_ip": "192.168.1.20"})
	_ = doJSON(t, handler, "POST", "/api/desktop", map[string]any{"key": string(domain.ComposeKey("media", "jellyfin"))})
	rec := doJSON(t, handler, "GET", "/api/desktop", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list status = %d", rec.Code)
	}
	var listed struct {
		Shortcuts []map[string]any `json:"shortcuts"`
	}
	decodeBody(t, rec, &listed)
	if len(listed.Shortcuts) != 1 {
		t.Fatalf("want 1 shortcut, got %d", len(listed.Shortcuts))
	}
	if listed.Shortcuts[0]["status"] != "ok" {
		t.Fatalf("status field = %v", listed.Shortcuts[0]["status"])
	}
	rec = doJSON(t, handler, "POST", "/api/desktop/reconcile", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("reconcile status = %d: %s", rec.Code, rec.Body.String())
	}
	var reports struct {
		Reports []FnosStatusReport `json:"reports"`
	}
	decodeBody(t, rec, &reports)
	if len(reports.Reports) != 1 || reports.Reports[0].Status != domain.DesktopOK {
		t.Fatalf("reports = %+v", reports.Reports)
	}
}

func TestIndexPage(t *testing.T) {
	handler, _, _, _ := newTestServer(t, nil)
	rec := doJSON(t, handler, "GET", "/", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "Docker 启动台") {
		t.Fatal("index page missing title")
	}
	rec = doJSON(t, handler, "GET", "/index.html", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("index.html status = %d", rec.Code)
	}
}

func TestUnknownAPIPath(t *testing.T) {
	handler, _, _, _ := newTestServer(t, nil)
	rec := doJSON(t, handler, "GET", "/api/unknown", nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d", rec.Code)
	}
}

func TestHostNetworkInspectPassed(t *testing.T) {
	d := &mockDiscovery{
		containers: []discovery.Container{
			{
				ID: "hostc", Names: []string{"/ha"}, Image: "homeassistant", State: "running",
			},
		},
	}
	d.inspectInfo = &discovery.InspectInfo{NetworkMode: "host", ExposedPorts: map[string]struct{}{"8123/tcp": {}}}
	handler, _, _, _ := newTestServer(t, d)
	doJSON(t, handler, "PUT", "/api/settings", map[string]any{"host_ip": "192.168.1.20"})
	rec := doJSON(t, handler, "GET", "/api/services", nil)
	if rec.Code != 200 {
		t.Fatalf("status = %d", rec.Code)
	}
	var out struct {
		Services []domain.ServiceView `json:"services"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(out.Services) != 1 {
		t.Fatalf("services = %d", len(out.Services))
	}
	v := out.Services[0]
	if len(v.Ports) != 1 || v.Ports[0].Port != 8123 || v.Ports[0].Source != "host-exposed" {
		t.Fatalf("host exposed ports not surfaced: %+v", v.Ports)
	}
	if v.Port != 8123 || v.URL == "" {
		t.Fatalf("port/url wrong: %d %q", v.Port, v.URL)
	}
}

func TestPutSettingsRefreshesAllTargetsEvenWithoutAutoFollow(t *testing.T) {
	handler, st, fake, dir := newTestServer(t, &mockDiscovery{})
	doJSON(t, handler, "PUT", "/api/settings", map[string]any{"host_ip": "192.168.1.20"})
	rec := doJSON(t, handler, "POST", "/api/desktop", map[string]any{"key": "standalone:web", "display_name": "Web"})
	if rec.Code != 200 {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	var created struct {
		Shortcut domain.ShortcutRecord `json:"shortcut"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	slug := created.Shortcut.Slug

	// Switch host with AutoFollowPort disabled: URL must still follow.
	rec2 := doJSON(t, handler, "PUT", "/api/settings", map[string]any{"host_ip": "10.1.1.1", "auto_follow_port": false})
	if rec2.Code != 200 {
		t.Fatalf("put settings: %d", rec2.Code)
	}
	updated, ok := st.Shortcut(slug)
	if !ok {
		t.Fatal("record missing")
	}
	if updated.URL != "http://10.1.1.1/" {
		t.Errorf("record URL = %q, want http://10.1.1.1/", updated.URL)
	}
	data, err := os.ReadFile(filepath.Join(dir, "targets", slug+".url"))
	if err != nil {
		t.Fatalf("target file: %v", err)
	}
	if strings.TrimSpace(string(data)) != "http://10.1.1.1/" {
		t.Errorf("target file = %q, want http://10.1.1.1/", string(data))
	}
	_ = fake
}

func TestDesktopReconcileKeepsPortWhenFollowingDisabled(t *testing.T) {
	for _, target := range []string{"http://192.168.1.20:8096/", "http://192.168.1.20/"} {
		t.Run(target, func(t *testing.T) {
			d := &mockDiscovery{containers: []discovery.Container{composeContainer()}}
			d.containers[0].Ports[0].PublicPort = 9090
			handler, st, _, _ := newTestServer(t, d)
			doJSON(t, handler, "PUT", "/api/settings", map[string]any{
				"host_ip": "192.168.1.20", "auto_follow_port": false,
			})
			if _, err := st.UpsertShortcut(domain.ShortcutRecord{
				Slug: "jellyfin-shortcut", Key: domain.ComposeKey("media", "jellyfin"), URL: target,
			}); err != nil {
				t.Fatal(err)
			}
			var listed struct {
				Shortcuts []desktopEntry `json:"shortcuts"`
			}
			decodeBody(t, doJSON(t, handler, "GET", "/api/desktop", nil), &listed)
			if len(listed.Shortcuts) != 1 || listed.Shortcuts[0].Status != domain.DesktopOK {
				t.Fatalf("a changed mapping must not mark a retained port stale: %+v", listed.Shortcuts)
			}
			doJSON(t, handler, "PUT", "/api/settings", map[string]any{"auto_follow_port": true})
			if rec, _ := st.Shortcut("jellyfin-shortcut"); rec.URL != "http://192.168.1.20:9090/" {
				t.Fatalf("enabling follow should adopt the current port: %+v", rec)
			}
			d.listErr = fmt.Errorf("Docker temporarily unavailable")
			doJSON(t, handler, "PUT", "/api/settings", map[string]any{"host_ip": "192.168.1.21"})
			if rec, _ := st.Shortcut("jellyfin-shortcut"); rec.URL != "http://192.168.1.21:9090/" {
				t.Fatalf("settings changes should preserve the last known port during an outage: %+v", rec)
			}
		})
	}
}

func TestServiceViewOnDesktopFields(t *testing.T) {
	handler, _, _, _ := newTestServer(t, &mockDiscovery{})
	doJSON(t, handler, "PUT", "/api/settings", map[string]any{"host_ip": "192.168.1.20"})
	doJSON(t, handler, "POST", "/api/desktop", map[string]any{"key": "standalone:web", "display_name": "Web"})
	rec := doJSON(t, handler, "GET", "/api/services", nil)
	var out struct {
		Services []domain.ServiceView `json:"services"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	// Discovery is empty; the desktop record is keyed but no view exists,
	// so nothing to assert about the view itself - instead assert through
	// the record + icon routes below. This test guards the route shape.
	rec2 := doJSON(t, handler, "GET", "/api/services/standalone:web/icon?size=64", nil)
	if rec2.Code != 200 {
		t.Fatalf("icon get = %d %s", rec2.Code, rec2.Body.String())
	}
	ct := rec2.Header().Get("Content-Type")
	if !strings.Contains(ct, "image/png") {
		t.Errorf("content type = %q", ct)
	}
}

func TestServiceIconRefresh(t *testing.T) {
	handler, _, _, _ := newTestServer(t, &mockDiscovery{})
	doJSON(t, handler, "PUT", "/api/settings", map[string]any{"host_ip": "192.168.1.20"})
	rec := doJSON(t, handler, "POST", "/api/services/standalone:web/icon/refresh", nil)
	if rec.Code != 200 {
		t.Fatalf("refresh = %d %s", rec.Code, rec.Body.String())
	}
	var out map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if out["source"] == "" {
		t.Errorf("source missing: %v", out)
	}
}

func TestIconUploadPinsOverrideIconID(t *testing.T) {
	handler, st, _, _ := newTestServer(t, &mockDiscovery{})
	// Build a small PNG.
	img := image.NewRGBA(image.Rect(0, 0, 32, 32))
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode: %v", err)
	}
	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	fw, _ := writer.CreateFormFile("icon", "icon.png")
	_, _ = fw.Write(buf.Bytes())
	_ = writer.Close()
	req := httptest.NewRequest("POST", "/api/services/standalone:web/icon", body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("upload = %d %s", rec.Code, rec.Body.String())
	}
	ov, ok := st.Override("standalone:web")
	if !ok || ov.IconID == "" {
		t.Errorf("override IconID not pinned: %v %v", ok, ov)
	}
}

// TestIconUploadSurvivesStaleRefresh guards the upload-persistence fix: the
// service-icon upload saves with source "upload", so a subsequent icon GET
// must serve the uploaded artwork instead of judging the cache stale
// (missing meta marker) and overwriting it with a resolved icon. The stale
// overwrite shows up as the meta source flipping from "upload" to "text".
func TestIconUploadSurvivesStaleRefresh(t *testing.T) {
	handler, _, _, dir := newTestServer(t, &mockDiscovery{})
	img := image.NewRGBA(image.Rect(0, 0, 32, 32))
	img.Set(0, 0, color.RGBA{R: 0xAB, G: 0xCD, B: 0xEF, A: 0xFF})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode: %v", err)
	}
	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	fw, _ := writer.CreateFormFile("icon", "icon.png")
	_, _ = fw.Write(buf.Bytes())
	_ = writer.Close()
	req := httptest.NewRequest("POST", "/api/services/standalone:web/icon", body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("upload = %d %s", rec.Code, rec.Body.String())
	}
	var out struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.ID == "" {
		t.Fatalf("decode upload resp: %v %s", err, rec.Body.String())
	}
	metaPath := filepath.Join(dir, "icons", out.ID+".meta")
	readSource := func() string {
		data, err := os.ReadFile(metaPath)
		if err != nil {
			t.Fatalf("read meta: %v", err)
		}
		return string(data)
	}
	if src := readSource(); src != "v3:upload" {
		t.Fatalf("meta after upload = %q, want v3:upload", src)
	}
	// GETs must not flip the source: with the pre-fix Save (no marker) the
	// first GET re-resolved and rewrote the meta as text/favicon.
	get := httptest.NewRequest("GET", "/api/services/standalone:web/icon?size=256", nil)
	getRec := httptest.NewRecorder()
	handler.ServeHTTP(getRec, get)
	if getRec.Code != 200 {
		t.Fatalf("get icon = %d %s", getRec.Code, getRec.Body.String())
	}
	if src := readSource(); src != "v3:upload" {
		t.Fatalf("meta after GET = %q, want v3:upload (upload was overwritten by stale refresh)", src)
	}
}

func TestDesktopListReportsRealReconcile(t *testing.T) {
	handler, st, _, _ := newTestServer(t, &mockDiscovery{containers: []discovery.Container{{ID: "web1", Names: []string{"/web"}, Image: "nginx", State: "running"}}})
	_ = doJSON(t, handler, "PUT", "/api/settings", map[string]any{"host_ip": "192.168.1.20"})
	_ = doJSON(t, handler, "POST", "/api/desktop", map[string]any{"key": "standalone:web", "display_name": "Web"})
	// Desync the record by hand so Reconcile reports out_of_sync.
	rec, _ := st.ShortcutByApp(domain.AppName("web-ebcf4d"))
	if rec.Slug == "" {
		t.Fatal("record missing")
	}
	rec.URL = "http://stale:1/"
	_, _ = st.UpsertShortcut(rec)
	out := doJSON(t, handler, "GET", "/api/desktop", nil)
	var listed struct {
		Shortcuts []desktopEntry `json:"shortcuts"`
	}
	decodeBody(t, out, &listed)
	if len(listed.Shortcuts) != 1 {
		t.Fatalf("want 1 shortcut, got %d", len(listed.Shortcuts))
	}
	entry := listed.Shortcuts[0]
	if entry.Status != domain.DesktopOutOfSync {
		t.Errorf("status = %q, want out_of_sync", entry.Status)
	}
	if entry.DesiredURL == "" {
		t.Errorf("desired_url missing")
	}
}
