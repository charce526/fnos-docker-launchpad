// Package domain defines core data structures and business rules for
// fnos-docker-launchpad.
// Pure logic layer: no filesystem, network, or exec dependencies.
package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

var (
	ErrValidation = fmt.Errorf("validation failed")
	ErrNotFound   = fmt.Errorf("record not found")
	ErrConflict   = fmt.Errorf("data conflict")
	ErrRefused    = fmt.Errorf("operation refused")
)

// AppPrefix is the managed sub-app namespace.
const AppPrefix = "fdl."

var slugPattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

const (
	MaxSlugLength    = 28
	MaxAppNameLength = 32
)

// ValidateSlug checks slug against [a-z0-9-] rules.
func ValidateSlug(slug string) error {
	if slug == "" {
		return fmt.Errorf("%w: slug must not be empty", ErrValidation)
	}
	if len(slug) > MaxSlugLength {
		return fmt.Errorf("%w: slug %q too long (max %d, got %d)", ErrValidation, slug, MaxSlugLength, len(slug))
	}
	if !slugPattern.MatchString(slug) {
		return fmt.Errorf("%w: slug %q must be [a-z0-9-] without leading/trailing dash", ErrValidation, slug)
	}
	return nil
}

// AppName builds "fnos-docker-launchpad.<slug>".
func AppName(slug string) string { return AppPrefix + slug }

// SlugOf strips the fnos-docker-launchpad. prefix; returns "" for unmanaged names.
func SlugOf(appName string) string {
	if !IsManagedApp(appName) {
		return ""
	}
	return strings.TrimPrefix(appName, AppPrefix)
}

// IsManagedApp reports whether appName belongs to this app namespace.
func IsManagedApp(appName string) bool { return strings.HasPrefix(appName, AppPrefix) }

// ValidateAppName validates a fnos-docker-launchpad.<slug> package name.
func ValidateAppName(appName string) error {
	if !IsManagedApp(appName) {
		return fmt.Errorf("%w: %q is not in the %q namespace", ErrValidation, appName, AppPrefix)
	}
	return ValidateSlug(strings.TrimPrefix(appName, AppPrefix))
}

// DeriveSlug compresses any name into a valid slug with optional discriminator.
func DeriveSlug(name, discriminator string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	var b strings.Builder
	b.Grow(len(name))
	lastDash := false
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			lastDash = false
		case r == '-', r == '_', r == '.', r == ' ', r == '/':
			if !lastDash {
				b.WriteRune('-')
				lastDash = true
			}
		}
	}
	base := strings.Trim(b.String(), "-")
	if base == "" {
		base = "app"
	}
	budget := MaxSlugLength - len(discriminator) - 1
	if budget < 3 {
		budget = 3
	}
	if len(base) > budget {
		base = strings.Trim(base[:budget], "-")
	}
	if base == "" {
		base = "app"
	}
	if discriminator == "" {
		return base
	}
	suffix := "-" + discriminator
	if len(base)+len(suffix) > MaxSlugLength {
		base = strings.Trim(base[:MaxSlugLength-len(suffix)], "-")
	}
	return base + suffix
}

// ShortHash returns a 6-char hex discriminator of the parts.
func ShortHash(parts ...string) string {
	h := sha256.New()
	for i, p := range parts {
		if i > 0 {
			h.Write([]byte{0})
		}
		h.Write([]byte(p))
	}
	return hex.EncodeToString(h.Sum(nil))[:6]
}

// ServiceKey is the stable primary key for a service.
type ServiceKey string

// ServiceKeyKind describes the key type.
type ServiceKeyKind string

const (
	KeyKindCompose    ServiceKeyKind = "compose"
	KeyKindStandalone ServiceKeyKind = "standalone"
)

// ComposeKey builds compose:<project>:<service>.
func ComposeKey(project, service string) ServiceKey {
	return ServiceKey("compose:" + project + ":" + service)
}

// StandaloneKey builds standalone:<container_name>.
func StandaloneKey(containerName string) ServiceKey {
	return ServiceKey("standalone:" + containerName)
}

// ParseServiceKey splits a ServiceKey into kind, project, name.
func ParseServiceKey(k ServiceKey) (kind ServiceKeyKind, project, name string) {
	s := string(k)
	switch {
	case strings.HasPrefix(s, "compose:"):
		rest := strings.TrimPrefix(s, "compose:")
		if i := strings.Index(rest, ":"); i >= 0 {
			return KeyKindCompose, rest[:i], rest[i+1:]
		}
		return KeyKindCompose, rest, ""
	case strings.HasPrefix(s, "standalone:"):
		return KeyKindStandalone, "", strings.TrimPrefix(s, "standalone:")
	default:
		return "", "", ""
	}
}

// AddressMode decides where the host part of an address comes from.
type AddressMode string

const (
	ModeGlobal AddressMode = "global"
	ModeIP     AddressMode = "ip"
	ModeDomain AddressMode = "domain"
	// ModeCustom carries a fully explicit URL in ServiceOverride.CustomURL:
	// scheme, host, port and path all come from the user entry and nothing
	// follows global settings or port changes.
	ModeCustom AddressMode = "custom"
)

// Normalize collapses empty/unknown values to ModeGlobal.
func (m AddressMode) Normalize() AddressMode {
	switch m {
	case ModeIP, ModeDomain, ModeCustom:
		return m
	}
	return ModeGlobal
}

// Scheme is the access protocol.
type Scheme string

const (
	SchemeHTTP  Scheme = "http"
	SchemeHTTPS Scheme = "https"
)

// Normalize collapses empty/unknown values to http.
func (s Scheme) Normalize() Scheme {
	if s == SchemeHTTPS {
		return SchemeHTTPS
	}
	return SchemeHTTP
}

// NormalizeForOverride keeps empty as "follow global" for per-service
// overrides; only explicit values are canonicalized.
func (s Scheme) NormalizeForOverride() Scheme {
	if s == SchemeHTTPS {
		return SchemeHTTPS
	}
	if s == SchemeHTTP {
		return SchemeHTTP
	}
	return "" // follow global
}

// Settings holds global settings.
type Settings struct {
	HostIP          string      `json:"host_ip,omitempty"`
	HostDomain      string      `json:"host_domain,omitempty"`
	DefaultMode     AddressMode `json:"default_mode"`
	DefaultScheme   Scheme      `json:"default_scheme"`
	DefaultOpenType string      `json:"default_open_type"`
	DefaultAllUsers bool        `json:"default_all_users"`
	AutoFollowPort  bool        `json:"auto_follow_port"`
	IgnoreTLSError  bool        `json:"ignore_tls_error,omitempty"`
	DockerSocket    string      `json:"docker_socket,omitempty"`
	AllowRemoteIcon bool        `json:"allow_remote_icon"`
}

// DefaultSettings returns factory settings.
func DefaultSettings() Settings {
	return Settings{
		DefaultMode:     ModeIP,
		DefaultScheme:   SchemeHTTP,
		DefaultOpenType: "url",
		DefaultAllUsers: false,
		AutoFollowPort:  true,
		DockerSocket:    "/var/run/docker.sock",
		AllowRemoteIcon: true,
	}
}

// Normalize collapses empty/invalid values.
func (s *Settings) Normalize() {
	// The global default is a concrete choice: ip or domain. "global" only
	// exists as a per-service override meaning "follow this setting".
	if s.DefaultMode == ModeDomain {
		s.DefaultMode = ModeDomain
	} else {
		s.DefaultMode = ModeIP
	}
	s.DefaultScheme = s.DefaultScheme.Normalize()
	if s.DefaultOpenType != "iframe" {
		s.DefaultOpenType = "url"
	}
	if s.DockerSocket == "" {
		s.DockerSocket = "/var/run/docker.sock"
	}
	s.HostIP = strings.TrimSpace(s.HostIP)
	s.HostDomain = strings.TrimSpace(s.HostDomain)
}

// ResolveHost returns the host for a mode; "" means no value configured.
func (s Settings) ResolveHost(mode AddressMode) string {
	switch mode.Normalize() {
	case ModeIP:
		return s.HostIP
	case ModeDomain:
		return s.HostDomain
	default:
		if s.DefaultMode == ModeDomain && s.HostDomain != "" {
			return s.HostDomain
		}
		return s.HostIP
	}
}

// ServiceOverride is a per-service user override.
type ServiceOverride struct {
	DisplayName string      `json:"display_name,omitempty"`
	Mode        AddressMode `json:"mode,omitempty"`
	Scheme      Scheme      `json:"scheme,omitempty"`
	Port        int         `json:"port,omitempty"`
	Path        string      `json:"path,omitempty"`
	Hidden      bool        `json:"hidden,omitempty"`
	Pinned      bool        `json:"pinned,omitempty"`
	AllUsers    *bool       `json:"all_users,omitempty"`
	// CustomURL is the fully explicit address used when Mode == custom.
	CustomURL string `json:"custom_url,omitempty"`
	// IconID pins an uploaded or resolved icon for this service.
	IconID string `json:"icon_id,omitempty"`
}

// Normalize collapses empty values.
func (o *ServiceOverride) Normalize() {
	o.DisplayName = strings.TrimSpace(o.DisplayName)
	o.Mode = o.Mode.Normalize()
	o.Scheme = o.Scheme.NormalizeForOverride()
	if o.Port < 0 || o.Port > 65535 {
		o.Port = 0
	}
	o.Path = strings.TrimSpace(o.Path)
	if o.Path != "" && !strings.HasPrefix(o.Path, "/") {
		o.Path = "/" + o.Path
	}
	o.CustomURL = SanitizeURL(strings.TrimSpace(o.CustomURL))
}

// PortCandidate is one accessible port candidate.
type PortCandidate struct {
	Port     int    `json:"port"`
	Private  int    `json:"private,omitempty"`
	Protocol string `json:"protocol,omitempty"`
	Source   string `json:"source,omitempty"`
	Score    int    `json:"score"`
}

// ServiceView is the merged discovery+override view.
type ServiceView struct {
	Key           ServiceKey      `json:"key"`
	Project       string          `json:"project,omitempty"`
	Service       string          `json:"service"`
	ContainerName string          `json:"container_name,omitempty"`
	Image         string          `json:"image,omitempty"`
	State         string          `json:"state,omitempty"`
	Status        string          `json:"status,omitempty"`
	DisplayName   string          `json:"display_name"`
	Ports         []PortCandidate `json:"ports,omitempty"`
	Port          int             `json:"port"`
	URL           string          `json:"url,omitempty"`
	Override      ServiceOverride `json:"override,omitempty"`
	IsInfra       bool            `json:"is_infra,omitempty"`
	Hidden        bool            `json:"hidden,omitempty"`
	Pinned        bool            `json:"pinned,omitempty"`
	// OnDesktop reports whether a desktop shortcut exists for this key.
	OnDesktop bool `json:"on_desktop,omitempty"`
	// ShortcutSlug links the deployed shortcut slug.
	ShortcutSlug string `json:"shortcut_slug,omitempty"`
	// IconID links the cached icon (api/services/<key>/icon).
	IconID string `json:"icon_id,omitempty"`
}

// BuildURL joins the canonical URL from settings + override + port.
// Returns "" when host or port is missing. A custom-mode override carries
// its own explicit URL and ignores settings and port entirely.
func BuildURL(settings Settings, key ServiceKey, ov ServiceOverride, port int) string {
	mode := ov.Mode.Normalize()
	if mode == ModeCustom {
		return SanitizeURL(strings.TrimSpace(ov.CustomURL))
	}
	host := settings.ResolveHost(mode)
	if host == "" {
		return ""
	}
	scheme := settings.DefaultScheme.Normalize()
	if ov.Scheme != "" {
		scheme = ov.Scheme.Normalize()
	}
	if ov.Port > 0 {
		port = ov.Port
	}
	path := ov.Path
	if path == "" {
		path = "/"
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	u := string(scheme) + "://" + host
	if port > 0 && !isDefaultPort(scheme, port) {
		u += ":" + strconv.Itoa(port)
	}
	u += path
	return SanitizeURL(u)
}

func isDefaultPort(scheme Scheme, port int) bool {
	if scheme == SchemeHTTPS {
		return port == 443
	}
	return port == 80
}

// SanitizeURL strips all control characters to prevent header injection.
func SanitizeURL(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
}

// DesktopStatus is the reconciliation result of one desktop shortcut:
// four actionable states plus "unknown" for when the app center itself
// could not be queried (reporting OK there would hide real breakage).
type DesktopStatus string

const (
	DesktopOK             DesktopStatus = "ok"
	DesktopOutOfSync      DesktopStatus = "out_of_sync"
	DesktopSourceMissing  DesktopStatus = "source_missing"
	DesktopDesktopMissing DesktopStatus = "desktop_missing"
	DesktopUnknown        DesktopStatus = "unknown"
)

// ShortcutRecord is one deployed desktop shortcut.
type ShortcutRecord struct {
	Key         ServiceKey `json:"key,omitempty"`
	Slug        string     `json:"slug"`
	AppName     string     `json:"app_name"`
	DisplayName string     `json:"display_name"`
	URL         string     `json:"url"`
	OpenType    string     `json:"open_type,omitempty"`
	AllUsers    bool       `json:"all_users"`
	IconID      string     `json:"icon_id,omitempty"`
	CreatedAt   string     `json:"created_at,omitempty"`
	UpdatedAt   string     `json:"updated_at,omitempty"`
}

// Validate checks record consistency.
func (r ShortcutRecord) Validate() error {
	if r.Slug == "" {
		return fmt.Errorf("%w: slug must not be empty", ErrValidation)
	}
	if err := ValidateSlug(r.Slug); err != nil {
		return err
	}
	if r.AppName == "" {
		r.AppName = AppName(r.Slug)
	}
	if r.AppName != AppName(r.Slug) {
		return fmt.Errorf("%w: app_name %q does not match slug %q", ErrValidation, r.AppName, r.Slug)
	}
	return nil
}

// IconRecord describes one cached icon.
type IconRecord struct {
	ID        string `json:"id"`
	Source    string `json:"source,omitempty"`
	Ref       string `json:"ref,omitempty"`
	CreatedAt string `json:"created_at,omitempty"`
}

// IconSizes are the two standard icon sizes.
var IconSizes = []int{64, 256}
