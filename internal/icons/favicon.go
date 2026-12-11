package icons

import (
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// userAgent is sent with every request; some sites refuse empty agents.
const userAgent = "Mozilla/5.0 (compatible; DockLaunch/1.0; +icon)"

// Page / icon byte caps: icon declarations live in <head>, so a bounded
// read is enough for the page and generous for the image itself.
const (
	faviconHTMLLimit  = 512 << 10
	faviconImageLimit = 4 << 20
)

var (
	// Case-insensitive tag scanning; sites emit LINK REL=ICON as often as
	// lowercase. Attribute values accept double quotes, single quotes and
	// unquoted forms.
	htmlLinkTagRe = regexp.MustCompile(`(?is)<link\b[^>]*>`)
	htmlMetaTagRe = regexp.MustCompile(`(?is)<meta\b[^>]*>`)
	htmlAttrRe    = regexp.MustCompile(`(?is)([a-zA-Z_:][-a-zA-Z0-9_:.]*)\s*=\s*("([^"]*)"|'([^']*)'|([^\s"'<>]+))`)
)

// FetchFavicon fetches the site icon for targetURL through fetch. Kept
// for compatibility with earlier callers and tests.
func FetchFavicon(targetURL string, fetch func(string) ([]byte, error), insecure bool) (image.Image, error) {
	return FetchFaviconBudget(targetURL, fetch, insecure, faviconBudget)
}

// FetchFaviconBudget fetches the site icon under a total deadline. The
// page fetch failing (401/403/500 or a redirect loop) is NOT fatal: the
// well-known root paths still get tried, which is what covers the most
// sites in practice.
func FetchFaviconBudget(targetURL string, fetch func(string) ([]byte, error), insecure bool, budget time.Duration) (image.Image, error) {
	_ = insecure // transport-level TLS handling lives in the pipeline client
	if fetch == nil {
		return nil, errors.New("icons: no fetch function configured")
	}
	targetURL = strings.TrimSpace(targetURL)
	if targetURL == "" {
		return nil, errors.New("icons: empty target url")
	}
	base, err := url.Parse(targetURL)
	if err != nil {
		return nil, fmt.Errorf("icons: bad target url %q: %w", targetURL, err)
	}
	if base.Scheme == "" {
		base.Scheme = "http"
	}
	if base.Host == "" {
		return nil, fmt.Errorf("icons: target url %q has no host", targetURL)
	}

	deadline := time.Now().Add(budget)

	// Candidate list, priority order:
	//   1. apple-touch-icon (high-res PNG)
	//   2. rel="icon" (mask-icon and .svg skipped - no SVG decoder)
	//   3. msapplication-TileImage
	//   4. inline data: URIs (decoded directly)
	//   5. root conventions: /favicon.ico, /apple-touch-icon.png,
	//      /favicon.png, /logo.png
	var link, tile, dataURIs []string
	if data, err := fetch(base.String()); err == nil {
		data = limitBytes(data, faviconHTMLLimit)
		if img, err := decodeImage(data); err == nil && img != nil {
			// The URL itself is an image (rare, e.g. .../logo.png).
			return img, nil
		}
		page := string(data)
		if looksLikeHTML(page) {
			for _, tag := range htmlLinkTagRe.FindAllString(page, -1) {
				attrs := parseHTMLAttrs(tag)
				rel := strings.ToLower(attrs["rel"])
				href := htmlUnescape(strings.TrimSpace(attrs["href"]))
				if rel == "" || href == "" {
					continue
				}
				switch {
				case strings.Contains(rel, "apple-touch-icon"):
					link = append(link, href)
				case strings.Contains(rel, "icon"):
					if strings.Contains(rel, "mask-icon") {
						continue
					}
					if strings.HasSuffix(strings.ToLower(href), ".svg") {
						continue
					}
					link = append(link, href)
				}
			}
			for _, tag := range htmlMetaTagRe.FindAllString(page, -1) {
				attrs := parseHTMLAttrs(tag)
				if strings.EqualFold(strings.TrimSpace(attrs["name"]), "msapplication-TileImage") {
					if c := htmlUnescape(strings.TrimSpace(attrs["content"])); c != "" {
						tile = append(tile, c)
					}
				}
			}
		}
	}

	var candidates []string
	for _, raw := range append(append(link, tile...), dataURIs...) {
		if strings.HasPrefix(raw, "data:image/") {
			if img := decodeDataURI(raw); img != nil {
				return img, nil
			}
			continue
		}
		if abs := resolveIconHref(raw, base); abs != "" {
			candidates = append(candidates, abs)
		}
	}
	// Root conventions: relative to the site ROOT, not the current path.
	root := base.Scheme + "://" + base.Host
	candidates = append(candidates,
		root+"/favicon.ico",
		root+"/apple-touch-icon.png",
		root+"/favicon.png",
		root+"/logo.png")

	seen := make(map[string]bool)
	for _, candidate := range candidates {
		if candidate == "" || seen[candidate] {
			continue
		}
		seen[candidate] = true
		if time.Now().After(deadline) {
			break
		}
		body, err := fetch(candidate)
		if err != nil {
			continue
		}
		img, err := decodeImage(limitBytes(body, faviconImageLimit))
		if err == nil && img != nil {
			return img, nil
		}
	}
	return nil, fmt.Errorf("icons: no favicon found for %s", targetURL)
}

// decodeDataURI decodes an inline data:image/...;base64 payload.
func decodeDataURI(raw string) image.Image {
	i := strings.Index(raw, ";base64,")
	if i < 0 {
		return nil
	}
	blob, err := base64.StdEncoding.DecodeString(raw[i+len(";base64,"):])
	if err != nil {
		return nil
	}
	img, err := decodeImage(blob)
	if err != nil {
		return nil
	}
	return img
}

func limitBytes(data []byte, n int) []byte {
	if len(data) > n {
		return data[:n]
	}
	return data
}

func looksLikeHTML(page string) bool {
	trimmed := strings.TrimSpace(page)
	head := trimmed
	if len(head) > 512 {
		head = head[:512]
	}
	return strings.HasPrefix(trimmed, "<") || strings.Contains(strings.ToLower(head), "<html")
}

// parseHTMLAttrs extracts name=value pairs from one tag. Values may use
// double quotes, single quotes or no quotes at all.
func parseHTMLAttrs(tag string) map[string]string {
	attrs := map[string]string{}
	for _, m := range htmlAttrRe.FindAllStringSubmatch(tag, -1) {
		name := strings.ToLower(m[1])
		value := m[3] // double-quoted
		if value == "" {
			value = m[4] // single-quoted
		}
		if value == "" {
			value = m[5] // unquoted
		}
		if _, exists := attrs[name]; !exists {
			attrs[name] = value
		}
	}
	return attrs
}

// htmlUnescape handles the few entities that appear inside href values.
var htmlEntities = strings.NewReplacer(
	"&amp;", "&",
	"&#38;", "&",
	"&quot;", "\u0022",
	"&#39;", "\u0027",
	"&apos;", "\u0027",
	"&lt;", "<",
	"&gt;", ">",
)

func htmlUnescape(s string) string { return htmlEntities.Replace(s) }

// resolveIconHref resolves href against pageURL into an absolute URL.
func resolveIconHref(href string, pageURL *url.URL) string {
	if href == "" || pageURL == nil {
		return ""
	}
	ref, err := url.Parse(href)
	if err != nil {
		return ""
	}
	abs := pageURL.ResolveReference(ref)
	if abs.Scheme != "http" && abs.Scheme != "https" {
		return ""
	}
	return abs.String()
}
