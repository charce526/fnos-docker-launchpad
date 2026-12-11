package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"docklaunch/internal/domain"
	"docklaunch/internal/icons"
	"docklaunch/internal/store"
)

func TestCustomDesktopShortcutLifecycle(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	fnosMgr := &FakeDesktopManager{}
	pipe := icons.New(dir, icons.Options{AllowRemote: false})
	h := New(Deps{Store: st, Icons: pipe, Fnos: fnosMgr, Version: "1.0.0"})

	// 1. Missing name -> 400
	req := httptest.NewRequest(http.MethodPost, "/api/desktop", bytes.NewBufferString(`{"url":"https://router.local"}`))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("missing name status = %d, want 400", rec.Code)
	}

	// 2. Invalid URL -> 400
	req = httptest.NewRequest(http.MethodPost, "/api/desktop", bytes.NewBufferString(`{"display_name":"路由器","url":"javascript:alert(1)"}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid url status = %d, want 400", rec.Code)
	}

	// 3. Generate default custom icon -> returns custom- id and serves PNG
	req = httptest.NewRequest(http.MethodPost, "/api/icons/default", bytes.NewBufferString(`{"name":"路由器"}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("custom default icon status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var iconResp struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &iconResp); err != nil || iconResp.ID == "" {
		t.Fatalf("unexpected icon response: %s", rec.Body.String())
	}
	getIcon := httptest.NewRequest(http.MethodGet, "/api/icons/"+iconResp.ID+"?size=64", nil)
	getIconRec := httptest.NewRecorder()
	h.ServeHTTP(getIconRec, getIcon)
	if getIconRec.Code != http.StatusOK || getIconRec.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("get custom icon failed: code=%d ct=%s", getIconRec.Code, getIconRec.Header().Get("Content-Type"))
	}

	// 4. Create a custom desktop shortcut with uploaded artwork.
	const uploadID = "custom-upload"
	if err := pipe.SaveWithSource(uploadID, icons.FromText("U", ""), "upload"); err != nil {
		t.Fatal(err)
	}
	body := `{"display_name":"路由器管理","url":"http://192.168.1.1","open_type":"url","all_users":true,"icon_id":"` + uploadID + `"}`
	req = httptest.NewRequest(http.MethodPost, "/api/desktop", bytes.NewBufferString(body))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("create custom shortcut status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var createResp struct {
		Shortcut domain.ShortcutRecord `json:"shortcut"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &createResp); err != nil {
		t.Fatalf("decode create resp: %v", err)
	}
	sc := createResp.Shortcut
	if sc.Key != "" || sc.URL != "http://192.168.1.1" || sc.DisplayName != "路由器管理" || !sc.AllUsers || sc.IconID != uploadID {
		t.Fatalf("unexpected custom shortcut record: %+v", sc)
	}

	// 5. PUT rejects non-http(s) URL
	badPut := httptest.NewRequest(http.MethodPut, "/api/desktop/"+sc.Slug, bytes.NewBufferString(`{"url":"javascript:alert(1)"}`))
	badPutRec := httptest.NewRecorder()
	h.ServeHTTP(badPutRec, badPut)
	if badPutRec.Code != http.StatusBadRequest {
		t.Fatalf("invalid put url status = %d, want 400", badPutRec.Code)
	}

	// 6. Reconcile treats custom shortcut as DesktopOK (never source_missing)
	req = httptest.NewRequest(http.MethodPost, "/api/desktop/reconcile", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("reconcile status = %d", rec.Code)
	}
	var recResp struct {
		Reports []FnosStatusReport `json:"reports"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &recResp); err != nil || len(recResp.Reports) != 1 || recResp.Reports[0].Status != domain.DesktopOK {
		t.Fatalf("unexpected reconcile reports: %s", rec.Body.String())
	}

	// 6. Custom shortcut appears in /api/services as a synthetic custom: view.
	list := httptest.NewRequest(http.MethodGet, "/api/services", nil)
	listRec := httptest.NewRecorder()
	h.ServeHTTP(listRec, list)
	if listRec.Code != http.StatusOK {
		t.Fatalf("services status = %d", listRec.Code)
	}
	var servicesResp struct {
		Services []domain.ServiceView `json:"services"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &servicesResp); err != nil {
		t.Fatalf("decode services: %v", err)
	}
	var found *domain.ServiceView
	for i := range servicesResp.Services {
		if servicesResp.Services[i].Key == domain.ServiceKey("custom:"+sc.Slug) {
			found = &servicesResp.Services[i]
			break
		}
	}
	if found == nil {
		t.Fatalf("custom shortcut missing from /api/services: %s", listRec.Body.String())
	}
	if found.DisplayName != "路由器管理" || found.URL != "http://192.168.1.1" || found.IconID != uploadID || !found.OnDesktop {
		t.Fatalf("unexpected custom service view: %+v", found)
	}

	// 7. Preview endpoint serves the same bytes the deploy fallback renders.
	prev := httptest.NewRequest(http.MethodGet, "/api/icons/preview?size=64&name="+url.QueryEscape("路由器管理"), nil)
	prevRec := httptest.NewRecorder()
	h.ServeHTTP(prevRec, prev)
	if prevRec.Code != http.StatusOK || prevRec.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("preview status = %d ct=%s body=%s", prevRec.Code, prevRec.Header().Get("Content-Type"), prevRec.Body.String())
	}
	fallback := icons.FromText("路由器管理", "")
	if !bytes.Equal(prevRec.Body.Bytes(), fallback.Small) {
		t.Fatalf("preview bytes differ from deploy fallback tile")
	}

	// An explicitly empty icon ID restores the name-based default on edit.
	reset := doJSON(t, h, "PUT", "/api/desktop/"+sc.Slug, map[string]string{"icon_id": ""})
	if reset.Code != http.StatusOK {
		t.Fatalf("reset icon: %d %s", reset.Code, reset.Body.String())
	}
	updated, ok := st.Shortcut(sc.Slug)
	if !ok || updated.IconID != "" || updated.DisplayName != "路由器管理" {
		t.Fatalf("reset icon did not preserve the name and clear the custom artwork: %+v", updated)
	}

	// 8. Invalid size rejected.
	prev = httptest.NewRequest(http.MethodGet, "/api/icons/preview?size=48&name=x", nil)
	prevRec = httptest.NewRecorder()
	h.ServeHTTP(prevRec, prev)
	if prevRec.Code != http.StatusBadRequest {
		t.Fatalf("preview invalid size status = %d, want 400", prevRec.Code)
	}
}

func TestLegacyDefaultShortcutUsesCurrentRenderer(t *testing.T) {
	handler, st, fake, dir := newTestServer(t, nil)
	pipe := icons.New(dir, icons.Options{})
	for _, icon := range []struct{ id, source string }{
		{"legacy-default-icon", "default"},
		{"saved-upload-icon", "upload"},
	} {
		if err := pipe.SaveWithSource(icon.id, icons.FromText("X", ""), icon.source); err != nil {
			t.Fatal(err)
		}
		if _, err := st.UpsertShortcut(domain.ShortcutRecord{
			Slug: icon.id, DisplayName: "路由", URL: "https://example.test", IconID: icon.id,
		}); err != nil {
			t.Fatal(err)
		}
	}
	for _, endpoint := range []struct{ method, path string }{
		{"GET", "/api/services"}, {"GET", "/api/desktop"}, {"POST", "/api/desktop/reconcile"},
	} {
		rec := doJSON(t, handler, endpoint.method, endpoint.path, nil)
		if rec.Code != http.StatusOK ||
			bytes.Contains(rec.Body.Bytes(), []byte(`"icon_id":"legacy-default-icon"`)) ||
			!bytes.Contains(rec.Body.Bytes(), []byte(`"icon_id":"saved-upload-icon"`)) {
			t.Fatalf("%s returned stale default art or dropped the upload: %s", endpoint.path, rec.Body.String())
		}
	}
	rec := doJSON(t, handler, "PUT", "/api/desktop/legacy-default-icon", map[string]string{})
	if rec.Code != http.StatusOK || len(fake.updateCalls) != 1 || fake.updateCalls[0].IconID != "" {
		t.Fatalf("redeploy should use the current name-based icon: %s", rec.Body.String())
	}
}
