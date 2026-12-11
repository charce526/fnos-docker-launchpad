package fnos

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"docklaunch/internal/domain"
)

func newTestService(t *testing.T, fake *FakeCLI) *Service {
	t.Helper()
	return NewService(Options{
		CLI:     fake,
		DataDir: t.TempDir(),
		Icons: func(req DeployRequest) (IconSet, error) {
			return testIconSet(t), nil
		},
		Now: func() time.Time { return time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC) },
	})
}

func TestServiceDeploy(t *testing.T) {
	fake := NewFakeCLI()
	svc := newTestService(t, fake)
	defer svc.Close()

	req := DeployRequest{
		Slug:        "jellyfin-abc123",
		DisplayName: "Jellyfin",
		URL:         "http://192.168.1.10:8096",
	}
	rec, err := svc.Deploy(req)
	if err != nil {
		t.Fatalf("Deploy: %v", err)
	}
	if rec.AppName != "fdl.jellyfin-abc123" {
		t.Errorf("record AppName = %q, want fdl.jellyfin-abc123", rec.AppName)
	}
	if rec.Slug != "jellyfin-abc123" || rec.DisplayName != "Jellyfin" {
		t.Errorf("record fields wrong: %+v", rec)
	}
	if rec.CreatedAt == "" || rec.UpdatedAt == "" {
		t.Errorf("record timestamps empty: %+v", rec)
	}

	calls := fake.CallLog()
	if len(calls) == 0 {
		t.Fatalf("no fake calls recorded")
	}
	if !fake.HasCall("install-local fdl.jellyfin-abc123") {
		t.Errorf("no install-local call recorded: %v", calls)
	}
	if !fake.HasCall("start fdl.jellyfin-abc123") {
		t.Errorf("initial deployment did not start the shortcut: %v", calls)
	}
	// The build dir handed to the CLI must live under the OS temp dir.
	installCall := ""
	for _, c := range calls {
		if strings.HasPrefix(c, "install-local fdl.jellyfin-abc123") {
			installCall = c
			break
		}
	}
	if !strings.Contains(installCall, "fnos-docker-launchpad-build-") {
		t.Errorf("install-local call missing temp build dir: %q", installCall)
	}

	// The runtime target file must exist with the URL.
	targetFile := filepath.Join(svc.DataDir(), "targets", "jellyfin-abc123.url")
	data, err := osReadTarget(t, targetFile)
	if err != nil {
		t.Fatalf("read target: %v", err)
	}
	if !strings.Contains(data, "http://192.168.1.10:8096") {
		t.Errorf("target file missing URL: %q", data)
	}
}

func TestServiceUpdatePreservesCreatedAt(t *testing.T) {
	fake := NewFakeCLI()
	svc := newTestService(t, fake)
	defer svc.Close()

	rec, err := svc.Deploy(DeployRequest{Slug: "sonar-111111", DisplayName: "Sonar", URL: "http://a:8989"})
	if err != nil {
		t.Fatalf("Deploy: %v", err)
	}
	updated, err := svc.Update(rec, DeployRequest{Slug: "sonar-111111", DisplayName: "Sonar", URL: "http://b:8989"})
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	if updated.CreatedAt != rec.CreatedAt {
		t.Errorf("CreatedAt changed: %q -> %q", rec.CreatedAt, updated.CreatedAt)
	}
	if updated.URL != "http://b:8989" {
		t.Errorf("URL not updated: %q", updated.URL)
	}
}

func TestFakeCLIUninstallRefusesNonManaged(t *testing.T) {
	fake := NewFakeCLI()
	fake.Seed("other.app", StateRunning)
	if err := fake.Uninstall("other.app"); !errors.Is(err, ErrRefused) {
		t.Errorf("fake.Uninstall(other.app) = %v, want ErrRefused", err)
	}
	if !fake.HasCall("uninstall other.app") {
		t.Errorf("refused uninstall not recorded: %v", fake.CallLog())
	}
	if _, ok := fake.Apps["other.app"]; !ok {

		t.Errorf("refused uninstall must not delete the app")
	}
}

func TestServiceRemoveMissingAppWhenCLIAvailable(t *testing.T) {
	fake := NewFakeCLI()
	svc := newTestService(t, fake)
	defer svc.Close()

	if err := svc.Remove("ghost-111111"); err != nil {
		t.Errorf("Remove for missing app: %v, want nil", err)
	}
	if fake.HasCall("uninstall fdl.ghost-111111") {
		t.Errorf("uninstall issued for a not-installed app")
	}
}

func TestServiceRemoveWhenCLIUnavailable(t *testing.T) {
	fake := NewFakeCLI()
	fake.AvailableFlag = false
	svc := newTestService(t, fake)
	defer svc.Close()

	if err := svc.Remove("ghost-111111"); err != nil {
		t.Errorf("Remove with unavailable CLI: %v, want nil", err)
	}
}

func TestServiceCleanupAll(t *testing.T) {
	fake := NewFakeCLI()
	fake.Seed("fdl.a-111111", StateRunning)
	fake.Seed("fdl.b-222222", StateStopped)
	fake.Seed("other.app", StateRunning)
	svc := newTestService(t, fake)
	defer svc.Close()

	removed, err := svc.CleanupAll()
	if err != nil {
		t.Fatalf("CleanupAll: %v", err)
	}
	if len(removed) != 2 {
		t.Fatalf("removed = %v, want exactly the two managed apps", removed)
	}
	if !fake.HasCall("uninstall fdl.a-111111") || !fake.HasCall("uninstall fdl.b-222222") {
		t.Errorf("managed apps not uninstalled: %v", fake.CallLog())
	}
	// The fake refuses non-managed names; service must not have tried.

	if fake.HasCall("uninstall other.app") {
		t.Errorf("service attempted to uninstall a non-managed app")
	}
	if _, ok := fake.Apps["other.app"]; !ok {
		t.Errorf("other.app was removed from fake; it must stay")
	}
}

// TestServiceReconcileListFailureUnknown guards the unknown-status fix:
// when the app-center CLI cannot be queried, every record must report
// "unknown" with the failure detail instead of a misleading OK.
func TestServiceReconcileListFailureUnknown(t *testing.T) {
	fake := NewFakeCLI()
	fake.ListErr = errors.New("cli broken")
	svc := newTestService(t, fake)
	defer svc.Close()

	records := []domain.ShortcutRecord{
		{Slug: "web-111111", AppName: domain.AppName("web-111111"), Key: "standalone:web", URL: "http://host:8080"},
	}
	reports := svc.Reconcile(records, nil, nil)
	if len(reports) != 1 {
		t.Fatalf("reports = %d, want 1", len(reports))
	}
	if reports[0].Status != domain.DesktopUnknown {
		t.Errorf("status = %s, want unknown", reports[0].Status)
	}
	if reports[0].Detail == "" {
		t.Errorf("detail must carry the failure reason")
	}
}

func TestServiceReconcile(t *testing.T) {
	fake := NewFakeCLI()
	fake.Seed(domain.AppName("present-111111"), StateRunning)
	fake.Seed(domain.AppName("stale-222222"), StateRunning)
	fake.Seed(domain.AppName("dead-444444"), StateRunning)
	fake.Seed(domain.AppName("standalone-5555"), StateRunning)
	svc := newTestService(t, fake)
	defer svc.Close()

	keyAlive := domain.ServiceKey("compose:p:svc1")
	keyDead := domain.ServiceKey("compose:p:svc2")
	alive := map[domain.ServiceKey]bool{keyAlive: true, keyDead: false}
	urls := map[domain.ServiceKey]string{
		keyAlive: "http://host:8080",
		keyDead:  "http://host:8080",
	}
	isAlive := func(k domain.ServiceKey) bool { return alive[k] }
	desired := func(k domain.ServiceKey) string { return urls[k] }

	records := []domain.ShortcutRecord{
		{Slug: "present-111111", AppName: domain.AppName("present-111111"), Key: keyAlive, URL: "http://host:8080"},
		{Slug: "stale-222222", AppName: domain.AppName("stale-222222"), Key: keyAlive, URL: "http://old:1"},
		{Slug: "gone-333333", AppName: domain.AppName("gone-333333"), Key: keyAlive, URL: "http://host:8080"},
		{Slug: "dead-444444", AppName: domain.AppName("dead-444444"), Key: keyDead, URL: "http://host:8080"},
		{Slug: "standalone-5555", AppName: domain.AppName("standalone-5555"), URL: "http://x:1"},
	}
	reports := svc.Reconcile(records, isAlive, desired)
	if len(reports) != len(records) {
		t.Fatalf("reports = %d, want %d", len(reports), len(records))
	}
	want := []domain.DesktopStatus{
		domain.DesktopOK,
		domain.DesktopOutOfSync,
		domain.DesktopDesktopMissing,
		domain.DesktopSourceMissing,

		// Non-keyed standalone record: URL is authoritative, app present.
		domain.DesktopOK,
	}
	for i, w := range want {
		if reports[i].Status != w {
			t.Errorf("report[%d] = %s, want %s", i, reports[i].Status, w)
		}
	}
	if reports[1].DesiredURL != "http://host:8080" {
		t.Errorf("out-of-sync DesiredURL = %q, want http://host:8080", reports[1].DesiredURL)
	}
}

func TestServiceSerialQueue(t *testing.T) {
	fake := NewFakeCLI()
	svc := newTestService(t, fake)
	defer svc.Close()

	const n = 3
	var (
		wg    sync.WaitGroup
		mu    sync.Mutex
		errs  []error
		slugs = []string{"alpha-111111", "beta-222222", "gamma-333333"}
	)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := svc.Deploy(DeployRequest{Slug: slugs[i], DisplayName: slugs[i], URL: "http://x:8080"})
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs = append(errs, err)
			}
		}(i)
	}
	wg.Wait()
	if len(errs) != 0 {
		t.Fatalf("concurrent deploys failed: %v", errs)
	}
	calls := fake.CallLog()
	installs := 0
	firstNonVolume := ""
	for _, c := range calls {
		if strings.HasPrefix(c, "install-local ") {
			installs++
			if firstNonVolume == "" {
				firstNonVolume = c
			}
		}
	}
	if installs != n {
		t.Errorf("install-local calls = %d, want %d", installs, n)
	}
	if !strings.HasPrefix(firstNonVolume, "install-local fdl.") {
		t.Errorf("first install call = %q, want a fdl.* install", firstNonVolume)
	}
	// All three apps registered.
	for _, slug := range slugs {
		if _, ok := fake.Apps[domain.AppName(slug)]; !ok {
			t.Errorf("app %s not registered after deploys", slug)
		}
	}
}

func TestServiceClosedQueue(t *testing.T) {
	fake := NewFakeCLI()
	svc := newTestService(t, fake)
	svc.Close()
	svc.Close() // double close must not panic

	if _, err := svc.Deploy(DeployRequest{Slug: "late-111111"}); err == nil {
		t.Errorf("Deploy after Close succeeded, want error")
	}
}

func TestParseHelpers(t *testing.T) {
	// ParseAppState order guard: stopped beats running.
	if got := ParseAppState("app is stopped"); got != StateStopped {
		t.Errorf("ParseAppState(stopped) = %s", got)
	}
	if got := ParseAppState("not running"); got != StateStopped {
		t.Errorf("ParseAppState(not running) = %s", got)
	}
	if got := ParseAppState("已停止"); got != StateStopped {
		t.Errorf("ParseAppState(已停止) = %s", got)
	}
	if got := ParseAppState("运行中 pid 123"); got != StateRunning {
		t.Errorf("ParseAppState(运行中) = %s", got)
	}
	if got := ParseAppState("whatever"); got != StateUnknown {
		t.Errorf("ParseAppState(unknown) = %s", got)
	}

	// ParseDefaultVolume.
	if v, err := ParseDefaultVolume("volume: 2\n"); err != nil || v != 2 {
		t.Errorf("ParseDefaultVolume = %d, %v", v, err)
	}
	if _, err := ParseDefaultVolume("-1"); err == nil {
		t.Errorf("ParseDefaultVolume(-1) succeeded, want error")
	}
	if _, err := ParseDefaultVolume("no digits"); err == nil {
		t.Errorf("ParseDefaultVolume(no digits) succeeded, want error")
	}

	// ParseAppList + ExtractManagedApps.
	list := ParseAppList("+----+\n│ a │ b │\n+----+\nother.app plain\n")
	managed := ExtractManagedApps([]string{"fdl.x-111111", "other.app", "fdl.x-111111"})
	if len(managed) != 1 || managed[0] != "fdl.x-111111" {
		t.Errorf("ExtractManagedApps = %v", managed)
	}
	_ = list

	// CleanCLIOutput drops progress noise.
	cleaned := CleanCLIOutput("Installing...\nerror: bad thing\n====")
	if cleaned != "error: bad thing" {
		t.Errorf("CleanCLIOutput = %q", cleaned)
	}
}

// osReadTarget reads a target file in tests.
func osReadTarget(t *testing.T, path string) (string, error) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func TestServiceDeployIconIDPriority(t *testing.T) {
	fake := NewFakeCLI()
	var mu sync.Mutex
	var got []DeployRequest
	svc := NewService(Options{
		CLI:     fake,
		DataDir: t.TempDir(),
		Icons: func(req DeployRequest) (IconSet, error) {
			mu.Lock()
			defer mu.Unlock()
			got = append(got, req)
			if req.IconID == "pinned-id" {
				return testIconSet(t), nil
			}
			return IconSet{}, errors.New("not found")
		},
		Now: func() time.Time { return time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC) },
	})
	defer svc.Close()

	_, err := svc.Deploy(DeployRequest{
		Key:         domain.StandaloneKey("web"),
		Slug:        "web-111111",
		DisplayName: "Web",
		URL:         "http://192.168.1.10:8080",
		IconID:      "pinned-id",
	})
	if err != nil {
		t.Fatalf("Deploy: %v", err)
	}
	if len(got) == 0 || got[0].IconID != "pinned-id" {
		t.Fatalf("resolver called with %v, want IconID pinned-id first", got)
	}
	// A successful pinned lookup must short-circuit: exactly one call.
	if len(got) != 1 {
		t.Fatalf("expected exactly one resolver call, got %d", len(got))
	}
}
