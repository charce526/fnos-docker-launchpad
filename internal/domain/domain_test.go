package domain

import (
	"strings"
	"testing"
)

func TestBuildURLGlobalIP(t *testing.T) {
	s := Settings{HostIP: "192.168.1.20"}
	got := BuildURL(s, ComposeKey("media", "jellyfin"), ServiceOverride{}, 8096)
	if got != "http://192.168.1.20:8096/" {
		t.Fatalf("BuildURL = %q, want http://192.168.1.20:8096/", got)
	}
}

func TestBuildURLDomainMode(t *testing.T) {
	s := Settings{HostDomain: "nas.home.lan"}
	got := BuildURL(s, StandaloneKey("web"), ServiceOverride{Mode: ModeDomain}, 80)
	if got != "http://nas.home.lan/" {
		t.Fatalf("BuildURL = %q, want http://nas.home.lan/ (default port omitted)", got)
	}
}

func TestBuildURLOverrideIPWhileDefaultDomain(t *testing.T) {
	s := Settings{HostDomain: "nas.home.lan", DefaultMode: ModeDomain}
	got := BuildURL(s, StandaloneKey("web"), ServiceOverride{Mode: ModeIP}, 8080)
	if got != "http://192.168.1.20:8080/" {
		// HostIP empty in this settings; expect empty result because ip mode has no value.
		if got != "" {
			t.Fatalf("BuildURL = %q, want empty (no host ip configured)", got)
		}
	}
}

func TestBuildURLHTTPSOmitsDefaultPort(t *testing.T) {
	s := Settings{HostIP: "10.0.0.2", DefaultScheme: SchemeHTTPS}
	got := BuildURL(s, StandaloneKey("web"), ServiceOverride{}, 443)
	if got != "https://10.0.0.2/" {
		t.Fatalf("BuildURL = %q, want https://10.0.0.2/", got)
	}
}

func TestBuildURLCustomModeUsesCustomURL(t *testing.T) {
	s := Settings{} // no host configured at all
	ov := ServiceOverride{Mode: ModeCustom, CustomURL: "https://nas.example.com:5001/web"}
	got := BuildURL(s, StandaloneKey("web"), ov, 0)
	if got != "https://nas.example.com:5001/web" {
		t.Fatalf("BuildURL = %q, want custom URL verbatim", got)
	}
	// Empty custom URL in custom mode yields "" (caller treats as unconfigured).
	if BuildURL(s, StandaloneKey("web"), ServiceOverride{Mode: ModeCustom}, 0) != "" {
		t.Fatalf("custom mode with empty CustomURL should yield empty URL")
	}
	// Control chars are stripped.
	ov.CustomURL = "http://a.test/\x01x"
	if got := BuildURL(s, StandaloneKey("web"), ov, 0); got != "http://a.test/x" {
		t.Fatalf("custom mode sanitize = %q", got)
	}
}

func TestBuildURLCustomPath(t *testing.T) {
	s := Settings{HostIP: "192.168.1.20"}
	got := BuildURL(s, StandaloneKey("web"), ServiceOverride{Path: "admin"}, 9000)
	if got != "http://192.168.1.20:9000/admin" {
		t.Fatalf("BuildURL = %q, want http://192.168.1.20:9000/admin", got)
	}
}

func TestBuildURLOverridePortWins(t *testing.T) {
	s := Settings{HostIP: "192.168.1.20"}
	got := BuildURL(s, StandaloneKey("web"), ServiceOverride{Port: 1234}, 9999)
	if !strings.HasSuffix(got, ":1234/") {
		t.Fatalf("BuildURL = %q, want override port 1234 to win", got)
	}
}

func TestBuildURLSanitizesControlChars(t *testing.T) {
	s := Settings{HostIP: "192.168.1.20"}
	evil := ServiceOverride{Path: "/x\r\nEvil: header"}
	got := BuildURL(s, StandaloneKey("web"), evil, 8080)
	if strings.ContainsAny(got, "\r\n") {
		t.Fatalf("BuildURL contains control characters: %q", got)
	}
}

func TestBuildURLMissingHost(t *testing.T) {
	got := BuildURL(Settings{}, StandaloneKey("web"), ServiceOverride{}, 80)
	if got != "" {
		t.Fatalf("BuildURL = %q, want empty when no host", got)
	}
}

func TestValidateSlug(t *testing.T) {
	valid := []string{"a", "app-1", "jellyfin-abc123", "0-0"}
	for _, s := range valid {
		if err := ValidateSlug(s); err != nil {
			t.Errorf("ValidateSlug(%q) = %v, want nil", s, err)
		}
	}
	invalid := []string{"", "A", "-lead", "trail-", "has space", "under_score", strings.Repeat("a", 33)}
	for _, s := range invalid {
		if err := ValidateSlug(s); err == nil {
			t.Errorf("ValidateSlug(%q) = nil, want error", s)
		}
	}
}

func TestManagedAppGate(t *testing.T) {
	if !IsManagedApp("fdl.jellyfin-abc123") {
		t.Error("fnos-docker-launchpad. prefix must be managed")
	}
	if IsManagedApp("other.app") || IsManagedApp("") {
		t.Error("foreign or empty names must not be managed")
	}
	if err := ValidateAppName("fdl.jellyfin-abc123"); err != nil {
		t.Errorf("ValidateAppName = %v, want nil", err)
	}
	if err := ValidateAppName("other.app"); err == nil {
		t.Error("ValidateAppName must refuse foreign namespaces")
	}
	if SlugOf("fdl.x") != "x" || SlugOf("other.x") != "" {
		t.Error("SlugOf roundtrip failed")
	}
}

func TestServiceKeyRoundtrip(t *testing.T) {
	ck := ComposeKey("media", "jellyfin")
	kind, project, service := ParseServiceKey(ck)
	if kind != KeyKindCompose || project != "media" || service != "jellyfin" {
		t.Errorf("compose parse = %v %v %v", kind, project, service)
	}
	sk := StandaloneKey("web")
	kind, _, service = ParseServiceKey(sk)
	if kind != KeyKindStandalone || service != "web" {
		t.Errorf("standalone parse = %v %v", kind, service)
	}
}

func TestDeriveSlug(t *testing.T) {
	if got := DeriveSlug("Jellyfin Server", "abc123"); got != "jellyfin-server-abc123" {
		t.Errorf("DeriveSlug = %q", got)
	}
	long := DeriveSlug(strings.Repeat("x", 60), "abc123")
	if len(long) != MaxSlugLength || !strings.HasSuffix(long, "abc123") {
		t.Errorf("DeriveSlug long = %q (len %d)", long, len(long))
	}
	if got := DeriveSlug("!!", ""); got != "app" {
		t.Errorf("DeriveSlug garbage = %q, want app", got)
	}
}
