// Package icons renders, resolves and caches launcher icons for services.
//
// Resolution order: the service site favicon (local URL first, then the
// configured target), the official dashboard-icons mirror, and finally a
// generated gradient text tile that always succeeds. The site favicon goes
// first because it is the exact web app artwork and an internal fetch costs
// milliseconds.
package icons

import (
	"bytes"
	"crypto/tls"
	"errors"
	"fmt"
	"image"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"docklaunch/internal/domain"
)

// Standard icon sizes and the per-favicon byte budget.
const (
	SizeSmall       = 64
	SizeLarge       = 256
	maxFaviconBytes = 2 << 20
)

// IconSet holds both cached sizes of one icon as PNG bytes.
type IconSet struct {
	Small []byte `json:"small"`
	Large []byte `json:"large"`
}

// Valid reports whether both sizes carry PNG data.
func (s IconSet) Valid() bool {
	return isPNG(s.Small) && isPNG(s.Large)
}

func isPNG(data []byte) bool {
	return len(data) >= 8 && bytes.HasPrefix(data, []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A})
}

// Options configures a Pipeline.
type Options struct {
	AllowRemote bool
	InsecureTLS bool
	Fetch       func(url string) ([]byte, error)
	Now         func() time.Time
}

// Pipeline resolves icons and caches them under <dataDir>/icons.
//
// optsMu guards opts and client: SetOptions rewrites them at runtime (PUT
// /api/settings) while concurrent icon requests read them, so every reader
// takes a consistent snapshot under the read lock instead of touching the
// fields unlocked.
type Pipeline struct {
	iconsDir string
	opts     Options
	client   *http.Client
	optsMu   sync.RWMutex
	mu       sync.Mutex
}

// New creates a pipeline rooted at dataDir/icons.
func New(dataDir string, opts Options) *Pipeline {
	iconsDir := filepath.Join(dataDir, "icons")
	_ = os.MkdirAll(iconsDir, 0o755)
	p := &Pipeline{iconsDir: iconsDir, opts: opts}
	if opts.Fetch == nil {
		p.client = newHTTPClient(opts.InsecureTLS, 5*time.Second)
	}
	return p
}

// snapshot returns a consistent view of the runtime options and client.
func (p *Pipeline) snapshot() (Options, *http.Client) {
	p.optsMu.RLock()
	defer p.optsMu.RUnlock()
	return p.opts, p.client
}

// SetOptions updates runtime options so settings changes take effect
// immediately, not only on the next process start.
func (p *Pipeline) SetOptions(opts Options) {
	p.optsMu.Lock()
	defer p.optsMu.Unlock()
	opts.Fetch = p.opts.Fetch // injected fetchers (tests) are not overridable
	p.opts = opts
	if opts.Fetch == nil {
		p.client = newHTTPClient(opts.InsecureTLS, 5*time.Second)
	}
}

// newHTTPClient builds one client with the redirect cap and optional
// self-signed-certificate tolerance.
func newHTTPClient(insecure bool, timeout time.Duration) *http.Client {
	transport := http.DefaultTransport
	if tr, ok := http.DefaultTransport.(*http.Transport); ok {
		tr = tr.Clone()
		if tr.TLSClientConfig == nil {
			tr.TLSClientConfig = &tls.Config{}
		}
		tr.TLSClientConfig.InsecureSkipVerify = insecure
		transport = tr
	}
	return &http.Client{
		Timeout: timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return fmt.Errorf("icons: stopped after %d redirects", len(via))
			}
			return nil
		},
		Transport: transport,
	}
}

// IconsDir returns the cache directory.
func (p *Pipeline) IconsDir() string { return p.iconsDir }

// fetch downloads url through the injected fetcher or the built-in client,
// capping the response at 4 MiB.
func (p *Pipeline) fetch(url string) ([]byte, error) {
	opts, client := p.snapshot()
	if opts.Fetch != nil {
		return opts.Fetch(url)
	}
	if client == nil {
		return nil, errors.New("icons: no http client configured")
	}
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("icons: fetch %s: HTTP %d", url, resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 4<<20))
}

func (p *Pipeline) fetcher() func(string) ([]byte, error) {
	opts, client := p.snapshot()
	if opts.Fetch != nil {
		return opts.Fetch
	}
	if client != nil {
		return p.fetch
	}
	return nil
}

// Save stores both sizes under the sanitized id as <id>_64.png and
// <id>_256.png, recording the source in <id>.meta.
func (p *Pipeline) Save(id string, set IconSet) error {
	return p.SaveWithSource(id, set, "")
}

// SaveWithSource stores both sizes plus a <id>.meta marker describing
// where the icon came from ("upload", "favicon", "mirror:<name>" or
// "text"). The marker drives the stale-cache refresh logic.
func (p *Pipeline) SaveWithSource(id string, set IconSet, source string) error {
	id = safeID(id)
	if id == "" {
		return fmt.Errorf("%w: icon id must not be empty", domain.ErrValidation)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := os.MkdirAll(p.iconsDir, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(p.iconsDir, fmt.Sprintf("%s_%d.png", id, SizeSmall)), set.Small, 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(p.iconsDir, fmt.Sprintf("%s_%d.png", id, SizeLarge)), set.Large, 0o644); err != nil {
		return err
	}
	if source != "" {
		meta := "v3:" + source
		if opts, _ := p.snapshot(); opts.Now != nil {
			meta += ":" + fmt.Sprint(opts.Now().Unix())
		}
		if err := os.WriteFile(filepath.Join(p.iconsDir, id+".meta"), []byte(meta), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// Source reads the <id>.meta marker; the second result is false when the
// marker is missing (a legacy cache or an unknown id).
func (p *Pipeline) Source(id string) (string, bool) {
	id = safeID(id)
	if id == "" {
		return "", false
	}
	data, err := os.ReadFile(filepath.Join(p.iconsDir, id+".meta"))
	if err != nil {
		return "", false
	}
	value := strings.TrimSpace(string(data))
	value = strings.TrimPrefix(value, "v3:")
	// v2-era caches were produced by the broken Resize (cropped icons):
	// treat them as missing so they re-resolve. upload survives any era.
	if strings.HasPrefix(value, "v2:") {
		if strings.HasPrefix(value, "v2:upload") {
			value = strings.TrimPrefix(value, "v2:")
		} else {
			return "", false
		}
	}
	if value == "" {
		return "", false
	}
	if i := strings.Index(value, ":"); i >= 0 {
		value = value[:i]
	}
	return value, true
}

// MetaStamp returns the unix stamp stored in the meta marker (0 when
// absent), used to age out stale text tiles.
func (p *Pipeline) MetaStamp(id string) int64 {
	id = safeID(id)
	if id == "" {
		return 0
	}
	data, err := os.ReadFile(filepath.Join(p.iconsDir, id+".meta"))
	if err != nil {
		return 0
	}
	parts := strings.Split(strings.TrimSpace(string(data)), ":")
	if len(parts) < 3 {
		return 0
	}
	var stamp int64
	for _, c := range []byte(parts[2]) {
		if c < '0' || c > '9' {
			return 0
		}
		stamp = stamp*10 + int64(c-'0')
	}
	return stamp
}

// Get loads one cached size from disk.
func (p *Pipeline) Get(id string, size int) ([]byte, bool) {
	id = safeID(id)
	if id == "" {
		return nil, false
	}
	data, err := os.ReadFile(filepath.Join(p.iconsDir, fmt.Sprintf("%s_%d.png", id, size)))
	if err != nil {
		return nil, false
	}
	return data, true
}

// GetSet returns both desktop sizes. An existing size can supply a missing
// one without discarding the original cached artwork.
func (p *Pipeline) GetSet(id string) (IconSet, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	small, _ := p.Get(id, SizeSmall)
	large, _ := p.Get(id, SizeLarge)
	if isPNG(small) && isPNG(large) {
		return IconSet{Small: small, Large: large}, true
	}
	if isPNG(large) {
		if set, err := FromUpload(large); err == nil {
			set.Large = large
			return set, true
		}
	}
	if isPNG(small) {
		if set, err := FromUpload(small); err == nil {
			set.Small = small
			return set, true
		}
	}
	return IconSet{}, false
}

// ClearAuto removes every non-upload cached icon (text tiles, favicons,
// mirror fetches) and returns how many ids were dropped. User uploads
// carry source=upload in their meta marker and are never touched.
func (p *Pipeline) ClearAuto() (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	entries, err := os.ReadDir(p.iconsDir)
	if err != nil {
		return 0, err
	}
	removed := 0
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".meta") {
			continue
		}
		id := strings.TrimSuffix(name, ".meta")
		data, err := os.ReadFile(filepath.Join(p.iconsDir, name))
		if err != nil {
			continue
		}
		source := strings.TrimPrefix(strings.TrimSpace(string(data)), "v3:")
		source = strings.TrimPrefix(source, "v2:")
		if i := strings.Index(source, ":"); i >= 0 {
			source = source[:i]
		}
		if source == "upload" || source == "default" {
			continue
		}
		_ = os.Remove(filepath.Join(p.iconsDir, id+"_64.png"))
		_ = os.Remove(filepath.Join(p.iconsDir, id+"_256.png"))
		_ = os.Remove(filepath.Join(p.iconsDir, name))
		removed++
	}
	return removed, nil
}

// safeID maps any id onto the [a-z0-9-] slug charset used on disk.
func safeID(id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return ""
	}
	return domain.DeriveSlug(id, "")
}

// ResolveInput describes one icon resolution request.
type ResolveInput struct {
	Image       string // container image ref
	DisplayName string
	LocalURL    string // http://127.0.0.1:<port> direct probe (preferred)
	TargetURL   string // user-visible service URL
	Running     bool   // container is running (enables favicon first)
}

// faviconBudget caps one icon resolution: internal favicons answer in
// milliseconds, each external CDN request gets 2.5s inside a 4s budget.
const faviconBudget = 4 * time.Second

// Resolve builds an icon for a service and reports where it came from.
// It never fails: the generated text tile is always available.
//
// Order: site favicon (local probe first, then the target URL), then the
// official mirror, then the text tile. A tiny favicon (< 32 px) does not
// win over a high-res mirror entry for known aliases.
func (p *Pipeline) Resolve(in ResolveInput) (IconSet, string, error) {
	fetcher := p.fetcher()
	opts, _ := p.snapshot()
	if fetcher == nil {
		return FromText(in.DisplayName, in.Image), "text", nil
	}

	// Level 1: the site own favicon - exact match, internal fetch is fast.
	if in.Running && (in.LocalURL != "" || in.TargetURL != "") {
		urls := make([]string, 0, 2)
		if in.LocalURL != "" {
			urls = append(urls, in.LocalURL)
		}
		if in.TargetURL != "" {
			urls = append(urls, in.TargetURL)
		}
		for _, site := range urls {
			img, err := FetchFaviconBudget(site, fetcher, opts.InsecureTLS, faviconBudget)
			if err != nil || img == nil {
				continue
			}
			if isVisuallyEmpty(img) {
				// Blank / fully transparent favicon: fall through to the
				// next level instead of rendering an invisible tile.
				continue
			}
			if minSide(img) < 32 && HasMirrorAlias(in.Image) {
				// A 16x16 ico says little; a known alias has a crisp PNG.
				continue
			}
			if set, err := fromImage(img); err == nil {
				return set, "favicon", nil
			}
		}
	}

	// Level 2: the official mirror (external CDN, AllowRemote gated,
	// exact-alias only).
	if opts.AllowRemote && HasMirrorAlias(in.Image) {
		deadline := time.Now().Add(faviconBudget)
		for _, keyword := range ImageKeywords(in.Image) {
			alias := AliasFor(keyword)
			if alias == "" {
				continue
			}
			for _, tmpl := range cdnTemplates {
				if time.Now().After(deadline) {
					break
				}
				data, err := p.fetchTimeout(strings.Replace(tmpl, "%s", alias, 1), 2500*time.Millisecond)
				if err != nil {
					continue
				}
				src, err := decodeImage(data)
				if err != nil || src == nil {
					continue
				}
				if isVisuallyEmpty(src) {
					continue
				}
				set, err := fromImage(src)
				if err != nil {
					continue
				}
				return set, "mirror:" + alias, nil
			}
		}
	}

	// Level 3: the gradient text tile.
	return FromText(in.DisplayName, in.Image), "text", nil
}

// isVisuallyEmpty rejects icons that are (almost) fully transparent:
// sites occasionally serve blank favicons, and rendering one produces
// the infamous invisible tile. Fewer than 1% pixels with alpha > 16
// counts as empty.
func isVisuallyEmpty(img image.Image) bool {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return true
	}
	total := w * h
	opaque := 0
	// Sample on a coarse grid: 64x64 samples are plenty to detect a blank
	// icon and keep the check O(1) for huge sources.
	step := 1
	if total > 64*64 {
		step = int(math.Sqrt(float64(total)/float64(64*64))) + 1
	}
	count := 0
	for y := b.Min.Y; y < b.Max.Y; y += step {
		for x := b.Min.X; x < b.Max.X; x += step {
			count++
			_, _, _, a := img.At(x, y).RGBA()
			if a>>8 > 16 {
				opaque++
			}
		}
	}
	if count == 0 {
		return true
	}
	return float64(opaque)/float64(count) < 0.01
}
func minSide(img image.Image) int {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if h < w {
		w = h
	}
	return w
}

// HasMirrorAlias reports whether the image name maps to a known
// dashboard-icons entry (after keyword extraction).
func HasMirrorAlias(image string) bool {
	for _, keyword := range ImageKeywords(image) {
		if AliasFor(keyword) != "" {
			return true
		}
	}
	return false
}

// fetchTimeout runs one fetch under a per-request deadline. Injected
// fetchers (tests) have no per-call timeout hook and are called as-is.
func (p *Pipeline) fetchTimeout(url string, timeout time.Duration) ([]byte, error) {
	opts, base := p.snapshot()
	if opts.Fetch != nil {
		return opts.Fetch(url)
	}
	if base == nil {
		return nil, errors.New("icons: no http client configured")
	}
	client := *base
	client.Timeout = timeout
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("icons: fetch %s: HTTP %d", url, resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 4<<20))
}

// fromImage scales one source image into the two cached sizes.
func fromImage(src image.Image) (IconSet, error) {
	if src == nil {
		return IconSet{}, fmt.Errorf("icons: nil source image")
	}
	small, err := encodePNG(Resize(src, SizeSmall, SizeSmall))
	if err != nil {
		return IconSet{}, err
	}
	large, err := encodePNG(Resize(src, SizeLarge, SizeLarge))
	if err != nil {
		return IconSet{}, err
	}
	return IconSet{Small: small, Large: large}, nil
}

// FromUpload converts an uploaded PNG, JPEG or GIF into both cached sizes.
func FromUpload(data []byte) (IconSet, error) {
	img, err := decodeUpload(data)
	if err != nil {
		return IconSet{}, err
	}
	return fromImage(img)
}

func decodeUpload(data []byte) (image.Image, error) {
	pngOK := isPNG(data)
	jpegOK := len(data) >= 3 && data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF
	gifOK := len(data) >= 4 && string(data[:4]) == "GIF8"
	if !pngOK && !jpegOK && !gifOK {
		return nil, fmt.Errorf("%w: upload must be a PNG, JPEG or GIF image", domain.ErrValidation)
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("%w: cannot decode uploaded image: %v", domain.ErrValidation, err)
	}
	return img, nil
}

// FromText renders a gradient letter tile for the display name.
func FromText(name, fallback string) IconSet {
	text := strings.TrimSpace(name)
	if text == "" {
		text = strings.TrimSpace(fallback)
	}
	if text == "" {
		text = "D"
	}
	small, err := encodePNG(RenderTextIcon(text, SizeSmall))
	if err != nil {
		return IconSet{}
	}
	large, err := encodePNG(RenderTextIcon(text, SizeLarge))
	if err != nil {
		return IconSet{}
	}
	return IconSet{Small: small, Large: large}
}

// RenderTextPNG renders the deterministic gradient letter tile for a name
// and encodes it as PNG without reading or writing the icon cache. The
// preview endpoint serves it so modal previews match, byte for byte, the
// icon a deploy without an explicit icon bakes into the desktop package.
func RenderTextPNG(name string, size int) ([]byte, error) {
	return encodePNG(RenderTextIcon(name, size))
}

// ImageKeywords extracts icon-name candidates from a container image ref.
//
// The tag/digest cut looks at the LAST path segment only, so a private
// registry with a port (192.168.1.10:5000/org/jellyfin:latest) keeps its
// name intact. No blind first-segment stripping: docker-proxy must not
// become docker. Explicit technical suffixes (-server, -web, -ui, -app,
// -rs, -go, -docker, -official) are stripped as secondary candidates.
func ImageKeywords(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	// Split off the last path segment first; only its tag/digest is cut.
	name := raw
	prefix := ""
	if i := strings.LastIndex(raw, "/"); i >= 0 {
		prefix = raw[:i+1]
		name = raw[i+1:]
	}
	if i := strings.IndexAny(name, ":@"); i >= 0 {
		name = name[:i]
	}
	name = strings.Trim(name, "/")
	if name == "" {
		return nil
	}
	// Strip the registry host from the prefix when present.
	if prefix != "" {
		first := strings.TrimSuffix(prefix, "/")
		if i := strings.Index(first, "/"); i >= 0 {
			first = first[:i]
		}
		if strings.ContainsAny(first, ".:") || first == "localhost" {
			prefix = ""
		}
	}

	var out []string
	seen := make(map[string]bool)
	add := func(s string) {
		s = domain.DeriveSlug(s, "")
		if s == "" || seen[s] {
			return
		}
		seen[s] = true
		out = append(out, s)
	}

	add(name) // full last segment always leads
	if alias := AliasFor(name); alias != "" && alias != name {
		add(alias) // canonical alias form
	}
	// Strip one explicit technical suffix (not blind prefixes).
	for _, suffix := range []string{"-server", "-web", "-ui", "-app", "-rs", "-go", "-docker", "-official"} {
		if strings.HasSuffix(name, suffix) && len(name) > len(suffix)+1 {
			add(strings.TrimSuffix(name, suffix))
			break
		}
	}
	if prefix != "" {
		add(prefix + name) // full repo path flattened
	}
	return out
}

// aliases maps common image keywords to their dashboard-icons file names.
var aliases = map[string]string{
	"homeassistant":       "home-assistant",
	"home-assistant":      "home-assistant",
	"qbittorrent":         "qbittorrent",
	"jellyfin":            "jellyfin",
	"emby":                "emby",
	"plex":                "plex",
	"sonarr":              "sonarr",
	"radarr":              "radarr",
	"prowlarr":            "prowlarr",
	"lidarr":              "lidarr",
	"bazarr":              "bazarr",
	"overseerr":           "overseerr",
	"jellyseerr":          "jellyseerr",
	"transmission":        "transmission",
	"deluge":              "deluge",
	"portainer":           "portainer",
	"gitea":               "gitea",
	"minio":               "minio",
	"alist":               "alist",
	"nextcloud":           "nextcloud",
	"immich":              "immich",
	"memos":               "memos",
	"navidrome":           "navidrome",
	"audiobookshelf":      "audiobookshelf",
	"syncthing":           "syncthing",
	"vaultwarden":         "vaultwarden",
	"grafana":             "grafana",
	"prometheus":          "prometheus",
	"uptime-kuma":         "uptime-kuma",
	"cloudreve":           "cloudreve",
	"filebrowser":         "filebrowser",
	"code-server":         "code-server",
	"firefox":             "firefox",
	"mongodb":             "mongodb",
	"redis":               "redis",
	"mariadb":             "mariadb",
	"mysql":               "mysql",
	"postgres":            "postgres",
	"nginx-proxy-manager": "nginx-proxy-manager",
	"lucky":               "lucky",
	"kodbox":              "kodbox",
	"watchtower":          "watchtower",
	"nocobase":            "nocobase",
	"freshrss":            "freshrss",
	"duplicati":           "duplicati",
	"phpmyadmin":          "phpmyadmin",
	"easytier":            "easytier",
	"frp":                 "frp",
	"frpc":                "frp",
	"frps":                "frp",
	"taosync":             "taosync",
}

// AliasFor returns the canonical icon name for a known image keyword, or an
// empty string when the keyword is unknown.
func AliasFor(name string) string {
	return aliases[strings.ToLower(strings.TrimSpace(name))]
}

// cdnTemplates lists the icon mirrors, most reachable first.
var cdnTemplates = []string{
	"https://fastly.jsdelivr.net/gh/homarr-labs/dashboard-icons/png/%s.png",
	"https://gcore.jsdelivr.net/gh/homarr-labs/dashboard-icons/png/%s.png",
	"https://testingcf.jsdelivr.net/gh/homarr-labs/dashboard-icons/png/%s.png",
	"https://cdn.jsdelivr.net/gh/homarr-labs/dashboard-icons/png/%s.png",
}
