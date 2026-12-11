package store

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"docklaunch/internal/domain"
)

func TestOpenEmptyDirCreatesDefaults(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if s.Dir() != dir {
		t.Fatalf("Dir() = %q, want %q", s.Dir(), dir)
	}
	st := s.Settings()
	if !st.AutoFollowPort || st.DefaultMode != domain.ModeIP || st.DockerSocket != "/var/run/docker.sock" || st.DefaultAllUsers {
		t.Fatalf("default settings wrong: %+v", st)
	}
	data, err := os.ReadFile(filepath.Join(dir, configFile))
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	var p payload
	if err := json.Unmarshal(data, &p); err != nil {
		t.Fatalf("config not valid json: %v", err)
	}
	if !p.Settings.AutoFollowPort {
		t.Fatalf("persisted settings wrong: %+v", p.Settings)
	}
}

func TestSetSettingsReopenRetained(t *testing.T) {
	dir := t.TempDir()
	s, _ := Open(dir)
	st := domain.Settings{HostIP: "192.168.1.5", DefaultMode: domain.ModeDomain, DefaultScheme: domain.SchemeHTTPS, DefaultOpenType: "iframe", AutoFollowPort: false, DockerSocket: ""}
	if err := s.SetSettings(st); err != nil {
		t.Fatalf("SetSettings: %v", err)
	}
	s2, err := Open(dir)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	got := s2.Settings()
	if got.HostIP != "192.168.1.5" || got.DefaultMode != domain.ModeDomain || got.DefaultScheme != domain.SchemeHTTPS || got.DefaultOpenType != "iframe" || got.AutoFollowPort {
		t.Fatalf("settings not retained: %+v", got)
	}
	if got.DockerSocket != "/var/run/docker.sock" {
		t.Fatalf("docker socket not normalized: %q", got.DockerSocket)
	}
}

func TestCorruptConfigBackedUpAndDefaults(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, configFile), []byte("{not json"), 0o644); err != nil {
		t.Fatalf("write garbage: %v", err)
	}
	s, err := Open(dir)
	if err != nil {
		t.Fatalf("Open on corrupt: %v", err)
	}
	if !s.Settings().AutoFollowPort {
		t.Fatalf("defaults not restored")
	}
	matches, err := filepath.Glob(filepath.Join(dir, "*.corrupt-*"))
	if err != nil || len(matches) == 0 {
		t.Fatalf("corrupt backup missing: %v", err)
	}
}

func TestOverridesRoundtrip(t *testing.T) {
	dir := t.TempDir()
	s, _ := Open(dir)
	key := domain.ComposeKey("proj", "svc")
	if err := s.SetOverride("", domain.ServiceOverride{}); err == nil {
		t.Fatal("empty key should error")
	}
	ov := domain.ServiceOverride{DisplayName: " svc ", Mode: domain.ModeDomain, Scheme: domain.SchemeHTTPS, Port: 99999, Path: "app"}
	if err := s.SetOverride(key, ov); err != nil {
		t.Fatalf("SetOverride: %v", err)
	}
	got, ok := s.Override(key)
	if !ok || got.DisplayName != "svc" || got.Mode != domain.ModeDomain || got.Scheme != domain.SchemeHTTPS || got.Port != 0 || got.Path != "/app" {
		t.Fatalf("override wrong: %+v ok=%v", got, ok)
	}
	all := s.Overrides()
	if len(all) != 1 {
		t.Fatalf("want 1 override, got %d", len(all))
	}
	if err := s.DeleteOverride(domain.ComposeKey("proj", "other")); err == nil {
		t.Fatal("deleting missing override should error")
	}
	if err := s.DeleteOverride(key); err != nil {
		t.Fatalf("DeleteOverride: %v", err)
	}
	if _, ok := s.Override(key); ok {
		t.Fatal("override should be gone")
	}
}

func TestShortcutUpsertDelete(t *testing.T) {
	dir := t.TempDir()
	s, _ := Open(dir)
	if _, err := s.UpsertShortcut(domain.ShortcutRecord{Slug: "Bad Slug!"}); err == nil {
		t.Fatal("bad slug should be rejected")
	}
	first, err := s.UpsertShortcut(domain.ShortcutRecord{Slug: "my-app", DisplayName: "First"})
	if err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if first.AppName != "fdl.my-app" {
		t.Fatalf("app name default wrong: %q", first.AppName)
	}
	time.Sleep(1100 * time.Millisecond)
	second, err := s.UpsertShortcut(domain.ShortcutRecord{Slug: "my-app", DisplayName: "Second", Key: domain.StandaloneKey("c1")})
	if err != nil {
		t.Fatalf("upsert2: %v", err)
	}
	if second.CreatedAt != first.CreatedAt {
		t.Fatalf("CreatedAt changed: %q -> %q", first.CreatedAt, second.CreatedAt)
	}
	if second.UpdatedAt <= second.CreatedAt {
		t.Fatalf("UpdatedAt not bumped: %q vs %q", second.UpdatedAt, second.CreatedAt)
	}
	got, ok := s.Shortcut("my-app")
	if !ok || got.DisplayName != "Second" {
		t.Fatalf("shortcut mismatch: %+v ok=%v", got, ok)
	}
	if _, ok := s.ShortcutByApp("fdl.my-app"); !ok {
		t.Fatal("ShortcutByApp failed")
	}
	if _, ok := s.ShortcutByKey(domain.StandaloneKey("c1")); !ok {
		t.Fatal("ShortcutByKey failed")
	}
	removed, err := s.DeleteShortcut("my-app")
	if err != nil {
		t.Fatalf("DeleteShortcut: %v", err)
	}
	if removed.DisplayName != "Second" {
		t.Fatalf("removed record wrong: %+v", removed)
	}
	if _, err := s.DeleteShortcut("my-app"); err == nil {
		t.Fatal("deleting missing slug should error")
	}
}

func TestWriteTarget(t *testing.T) {
	dir := t.TempDir()
	s, _ := Open(dir)
	if err := s.WriteTarget("Bad Slug", "http://x"); err == nil {
		t.Fatal("invalid slug should error")
	}
	url := "http://127.0.0.1:9000/app"
	if err := s.WriteTarget("web", url); err != nil {
		t.Fatalf("WriteTarget: %v", err)
	}
	path := filepath.Join(dir, targetsDir, "web.url")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read target: %v", err)
	}
	if string(data) != url+"\n" {
		t.Fatalf("content = %q, want %q", string(data), url+"\n")
	}
	info, _ := os.Stat(path)
	m1 := info.ModTime()
	time.Sleep(60 * time.Millisecond)
	if err := s.WriteTarget("web", "  "+url+"  "); err != nil {
		t.Fatalf("rewrite same: %v", err)
	}
	info, _ = os.Stat(path)
	if runtime.GOOS != "windows" && !info.ModTime().Equal(m1) {
		t.Fatal("same url should not rewrite the file")
	}
	data, _ = os.ReadFile(path)
	if string(data) != url+"\n" {
		t.Fatalf("content changed: %q", string(data))
	}
}

func TestRefreshTargets(t *testing.T) {
	dir := t.TempDir()
	s, _ := Open(dir)
	if err := s.WriteTarget("old", "http://old"); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if err := s.RefreshTargets(map[string]string{"keep": "http://keep", "old": "http://new"}); err != nil {
		t.Fatalf("RefreshTargets: %v", err)
	}
	files, err := os.ReadDir(filepath.Join(dir, targetsDir))
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	names := map[string]bool{}
	for _, f := range files {
		names[f.Name()] = true
	}
	if len(names) != 2 || !names["keep.url"] || !names["old.url"] {
		t.Fatalf("targets wrong: %v", names)
	}
	data, _ := os.ReadFile(filepath.Join(dir, targetsDir, "old.url"))
	if strings.TrimSpace(string(data)) != "http://new" {
		t.Fatalf("old.url not updated: %q", string(data))
	}
}

func TestConcurrentSetSettings(t *testing.T) {
	dir := t.TempDir()
	s, _ := Open(dir)
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 10; i++ {
				st := domain.Settings{HostIP: fmt.Sprintf("10.0.%d.%d", g, i)}
				if err := s.SetSettings(st); err != nil {
					t.Errorf("SetSettings: %v", err)
					return
				}
			}
		}(g)
	}
	wg.Wait()
	data, err := os.ReadFile(filepath.Join(dir, configFile))
	if err != nil {
		t.Fatalf("read final config: %v", err)
	}
	var p payload
	if err := json.Unmarshal(data, &p); err != nil {
		t.Fatalf("final config invalid json: %v", err)
	}
}
