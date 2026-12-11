package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"docklaunch/internal/discovery"
	"docklaunch/internal/domain"
	"docklaunch/internal/fnos"
	"docklaunch/internal/httpapi"
	"docklaunch/internal/icons"
	"docklaunch/internal/store"
)

type iconRecordingCLI struct {
	*fnos.FakeCLI
	packaged icons.IconSet
}

func (c *iconRecordingCLI) InstallLocal(dir string, volume int) error {
	images := filepath.Join(dir, "app", "ui", "images")
	small, err := os.ReadFile(filepath.Join(images, "icon_64.png"))
	if err != nil {
		return err
	}
	large, err := os.ReadFile(filepath.Join(images, "icon_256.png"))
	if err != nil {
		return err
	}
	c.packaged = icons.IconSet{Small: small, Large: large}
	return c.FakeCLI.InstallLocal(dir, volume)
}

func TestDesktopPackageUsesLaunchpadIcon(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	artwork := icons.FromText("Z", "test favicon").Small
	pipe := icons.New(dir, icons.Options{Fetch: func(target string) ([]byte, error) {
		if strings.HasSuffix(target, "/favicon.ico") {
			return artwork, nil
		}
		return nil, fmt.Errorf("no fixture for %s", target)
	}})
	discover := discovery.NewMock(func(path string) ([]byte, error) {
		if path == "/containers/json?all=1" {
			return []byte(`[{"Id":"test","Names":["/web"],"State":"running","Image":"example/web",
				"Ports":[{"IP":"0.0.0.0","PrivatePort":80,"PublicPort":8080,"Type":"tcp"}]}]`), nil
		}
		return nil, fmt.Errorf("no fixture for %s", path)
	})
	cli := &iconRecordingCLI{FakeCLI: fnos.NewFakeCLI()}
	service := fnos.NewService(fnos.Options{CLI: cli, DataDir: dir})
	defer service.Close()
	handler := httpapi.New(httpapi.Deps{
		Store: st, Discovery: discover, Icons: pipe, Fnos: &fnosDesktopManager{service: service},
	})
	request := func(method, path, body string) []byte {
		t.Helper()
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, httptest.NewRequest(method, path, strings.NewReader(body)))
		if res.Code != http.StatusOK {
			t.Fatalf("%s %s: %d %s", method, path, res.Code, res.Body.String())
		}
		return res.Body.Bytes()
	}
	const smallURL = "/api/services/standalone:web/icon?size=64"
	const largeURL = "/api/services/standalone:web/icon?size=256"
	request("POST", "/api/desktop", `{"key":"standalone:web","slug":"web-shortcut","display_name":"Web"}`)
	key := domain.StandaloneKey("web")
	if source, _ := pipe.Source(httpapi.IconIDForService(key)); source != "favicon" {
		t.Fatalf("cold deploy should resolve the favicon, got %q", source)
	}
	if !bytes.Equal(cli.packaged.Small, request("GET", smallURL, "")) ||
		!bytes.Equal(cli.packaged.Large, request("GET", largeURL, "")) {
		t.Fatal("cold deployment and launchpad returned different artwork")
	}

	const uploadID = "uploaded-web-icon"
	uploaded := icons.FromText("U", "upload")
	if err := pipe.SaveWithSource(uploadID, uploaded, "upload"); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(pipe.IconsDir(), uploadID+"_256.png")); err != nil {
		t.Fatal(err)
	}
	if err := st.SetOverride(key, domain.ServiceOverride{IconID: uploadID}); err != nil {
		t.Fatal(err)
	}
	request("PUT", "/api/desktop/web-shortcut", `{"icon_id":"stale-shortcut-icon"}`)
	if !bytes.Equal(cli.packaged.Small, uploaded.Small) ||
		!bytes.Equal(cli.packaged.Small, request("GET", smallURL, "")) ||
		!bytes.Equal(cli.packaged.Large, request("GET", largeURL, "")) {
		t.Fatal("updating should use the current artwork and rebuild the missing desktop size")
	}

	request("POST", "/api/desktop", `{"slug":"router-shortcut","display_name":"路由","url":"http://192.0.2.1"}`)
	name := url.QueryEscape("路由")
	if !bytes.Equal(cli.packaged.Small, request("GET", "/api/icons/preview?size=64&name="+name, "")) ||
		!bytes.Equal(cli.packaged.Large, request("GET", "/api/icons/preview?size=256&name="+name, "")) {
		t.Fatal("custom shortcut and launchpad preview returned different Chinese artwork")
	}
}

func TestClearDesktopShortcuts(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	key := domain.StandaloneKey("container")
	if err := st.SetOverride(key, domain.ServiceOverride{DisplayName: "Renamed container", Hidden: true, Path: "/subpath"}); err != nil {
		t.Fatal(err)
	}
	for _, slug := range []string{"installed", "already-missing"} {
		rec := domain.ShortcutRecord{Slug: slug, Key: key, URL: "http://example.test"}
		if _, err := st.UpsertShortcut(rec); err != nil {
			t.Fatal(err)
		}
		if err := st.WriteTarget(slug, rec.URL); err != nil {
			t.Fatal(err)
		}
	}
	fake := fnos.NewFakeCLI().
		Seed("fdl.installed", fnos.StateRunning).
		Seed("other.app", fnos.StateRunning)
	svc := fnos.NewService(fnos.Options{CLI: fake, DataDir: dir})
	defer svc.Close()

	fake.ListErr = errors.New("app center unavailable")
	if err := clearDesktopShortcuts(st, svc); err == nil || len(st.Shortcuts()) != 2 {
		t.Fatal("a failed app-center query must retain the shortcut records")
	}
	fake.ListErr = nil
	for range 2 {
		if err := clearDesktopShortcuts(st, svc); err != nil {
			t.Fatal(err)
		}
	}
	reopened, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(reopened.Shortcuts()) != 0 {
		t.Fatalf("shortcut records returned after reopening: %v", reopened.Shortcuts())
	}
	if override, ok := reopened.Override(key); !ok || override.DisplayName != "Renamed container" || !override.Hidden || override.Path != "/subpath" {
		t.Fatalf("container configuration lost: %+v", override)
	}
	entries, err := os.ReadDir(filepath.Join(dir, "targets"))
	if err != nil || len(entries) != 0 {
		t.Fatalf("redirect targets remain: %v (%v)", entries, err)
	}
	if !fake.HasCall("uninstall fdl.installed") || fake.HasCall("uninstall other.app") {
		t.Fatalf("unexpected app-center calls: %v", fake.CallLog())
	}
}

func TestResetPackageData(t *testing.T) {
	pkgVar := t.TempDir()
	dataDir := filepath.Join(pkgVar, "data")
	st, err := store.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	key := domain.StandaloneKey("container")
	if err := st.SetOverride(key, domain.ServiceOverride{Hidden: true, Pinned: true, Path: "/subpath"}); err != nil {
		t.Fatal(err)
	}
	settings := st.Settings()
	settings.HostIP = "192.0.2.1"
	if err := st.SetSettings(settings); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertShortcut(domain.ShortcutRecord{Slug: "custom-link", URL: "https://example.test/"}); err != nil {
		t.Fatal(err)
	}
	if err := st.WriteTarget("custom-link", "https://example.test/"); err != nil {
		t.Fatal(err)
	}
	iconsDir := filepath.Join(dataDir, "icons")
	if err := os.Mkdir(iconsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(iconsDir, "custom-link_64.png"), []byte("icon"), 0o644); err != nil {
		t.Fatal(err)
	}
	sibling := filepath.Join(pkgVar, "info.log")
	if err := os.WriteFile(sibling, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}

	fake := fnos.NewFakeCLI().Seed("fdl.custom-link", fnos.StateRunning).Seed("other.app", fnos.StateRunning)
	svc := fnos.NewService(fnos.Options{CLI: fake, DataDir: dataDir})
	defer svc.Close()
	if err := resetPackageData(pkgVar, t.TempDir(), svc); err == nil || len(fake.CallLog()) != 0 {
		t.Fatal("reset must reject an unrelated path before calling the app center")
	}
	fake.ListErr = errors.New("app center unavailable")
	if err := resetPackageData(pkgVar, dataDir, svc); err == nil {
		t.Fatal("reset must report desktop cleanup failure")
	}
	if _, err := os.Stat(filepath.Join(dataDir, "config.json")); err != nil {
		t.Fatalf("configuration removed after desktop cleanup failed: %v", err)
	}
	fake.ListErr = nil
	for range 2 {
		if err := resetPackageData(pkgVar, dataDir, svc); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(dataDir); !os.IsNotExist(err) {
		t.Fatalf("data directory should be absent: %v", err)
	}
	if _, err := os.Stat(sibling); err != nil || !fake.HasCall("uninstall fdl.custom-link") || fake.HasCall("uninstall other.app") {
		t.Fatalf("reset exceeded its scope or did not remove the managed app: %v, %v", err, fake.CallLog())
	}
	fresh, err := store.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	if fresh.Settings() != domain.DefaultSettings() || len(fresh.Overrides()) != 0 || len(fresh.Shortcuts()) != 0 {
		t.Fatal("reinstallation should start with default settings and no saved shortcuts or overrides")
	}
}

func TestWaitForAppUninstallRequiresFileAndRegistrationGone(t *testing.T) {
	const appName = "fnos-docker-launchpad"
	binary := filepath.Join(t.TempDir(), appName)
	if err := os.WriteFile(binary, []byte("installed"), 0o755); err != nil {
		t.Fatal(err)
	}
	cli := fnos.NewFakeCLI()
	wait := func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 35*time.Millisecond)
		defer cancel()
		return waitForAppUninstall(ctx, cli, binary, time.Millisecond)
	}
	if err := wait(); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("must wait while the executable is still installed: %v", err)
	}
	if cli.HasCall("list") {
		t.Fatal("must not query the app center while the installed executable remains")
	}
	if err := os.Remove(binary); err != nil {
		t.Fatal(err)
	}
	cli.Seed(appName, fnos.StateStopped)
	if err := wait(); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("must wait while the main app is still registered: %v", err)
	}
	delete(cli.Apps, appName)
	cli.ListErr = errors.New("app-center busy")
	if err := wait(); !errors.Is(err, cli.ListErr) {
		t.Fatalf("failed registry query must not allow cleanup: %v", err)
	}
	cli.ListErr = nil
	if err := wait(); err != nil {
		t.Fatalf("cleanup should proceed once both checks pass: %v", err)
	}
}

type uninstallResultCLI struct {
	*fnos.FakeCLI
	removeBeforeError bool
	failVerification  bool
}

func (c *uninstallResultCLI) Uninstall(appName string) error {
	if c.removeBeforeError {
		if err := c.FakeCLI.Uninstall(appName); err != nil {
			return err
		}
	}
	if c.failVerification {
		c.ListErr = errors.New("app-center query failed")
	}
	return errors.New("app-center uninstall returned an error")
}

func TestResetVerifiesShortcutRemovalAfterCLIError(t *testing.T) {
	for _, tc := range []struct {
		name              string
		removeBeforeError bool
		failVerification  bool
		wantReset         bool
	}{
		{name: "gone despite reported failure", removeBeforeError: true, wantReset: true},
		{name: "shortcut still installed"},
		{name: "removal could not be confirmed", removeBeforeError: true, failVerification: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pkgVar := t.TempDir()
			dataDir := filepath.Join(pkgVar, "data")
			if _, err := store.Open(dataDir); err != nil {
				t.Fatal(err)
			}
			cli := &uninstallResultCLI{
				FakeCLI:           fnos.NewFakeCLI().Seed("fdl.custom-link", fnos.StateRunning),
				removeBeforeError: tc.removeBeforeError,
				failVerification:  tc.failVerification,
			}
			svc := fnos.NewService(fnos.Options{CLI: cli, DataDir: dataDir})
			defer svc.Close()
			err := resetPackageData(pkgVar, dataDir, svc)
			if (err == nil) != tc.wantReset {
				t.Fatalf("resetPackageData returned %v, want reset=%v", err, tc.wantReset)
			}
			_, err = os.Stat(filepath.Join(dataDir, "config.json"))
			if tc.wantReset && !os.IsNotExist(err) || !tc.wantReset && err != nil {
				t.Fatalf("config.json state does not match reset result: %v", err)
			}
		})
	}
}
