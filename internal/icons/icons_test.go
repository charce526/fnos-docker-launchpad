package icons

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"

	"docklaunch/internal/domain"
	"errors"
)

func mustPNG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

func TestImageKeywords(t *testing.T) {
	cases := []struct {
		raw      string
		first    string
		contains string
	}{
		{"linuxserver/qbittorrent:latest", "qbittorrent", ""},
		{"postgres:16", "postgres", ""},
		{"ghcr.io/foo/bar-app:v1", "bar-app", ""},
		{"docker.io/library/postgres", "postgres", ""},
		{"mongo-express", "mongo-express", "mongo"},
	}
	for _, tc := range cases {
		got := ImageKeywords(tc.raw)
		if len(got) == 0 {
			t.Fatalf("ImageKeywords(%q) returned nothing", tc.raw)
		}
		if got[0] != tc.first {
			t.Errorf("ImageKeywords(%q)[0] = %q, want %q", tc.raw, got[0], tc.first)
		}
		if tc.contains != "" {
			found := false
			for _, k := range got {
				if strings.Contains(k, tc.contains) {
					found = true
				}
			}
			if !found {
				t.Errorf("ImageKeywords(%q) = %v, want a candidate containing %q", tc.raw, got, tc.contains)
			}
		}
	}
}

func TestImageKeywordsRegistryHost(t *testing.T) {
	got := ImageKeywords("ghcr.io/foo/bar-app:v1")
	for _, k := range got {
		if strings.Contains(k, "ghcr") {
			t.Errorf("registry host leaked into candidates: %v", got)
		}
	}
}

func TestAliasFor(t *testing.T) {
	if got := AliasFor("homeassistant"); got != "home-assistant" {
		t.Errorf("AliasFor(homeassistant) = %q, want home-assistant", got)
	}
	if got := AliasFor("unknown-thing"); got != "" {
		t.Errorf("AliasFor(unknown-thing) = %q, want empty", got)
	}
}

func TestFromText(t *testing.T) {
	set := FromText("Jellyfin", "")
	if !set.Valid() {
		t.Fatal("FromText produced an invalid IconSet")
	}
	img, err := png.Decode(bytes.NewReader(set.Large))
	if err != nil {
		t.Fatalf("decode large: %v", err)
	}
	b := img.Bounds()
	if b.Dx() != 256 || b.Dy() != 256 {
		t.Fatalf("large size = %dx%d, want 256x256", b.Dx(), b.Dy())
	}
	_, _, _, a := img.At(128, 128).RGBA()
	if a>>8 <= 200 {
		t.Fatalf("center alpha = %d, want > 200", a>>8)
	}
}

func TestFromUpload(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 32, 32))
	for y := 0; y < 32; y++ {
		for x := 0; x < 32; x++ {
			src.SetRGBA(x, y, color.RGBA{R: uint8(x * 8), G: uint8(y * 8), B: 0x40, A: 255})
		}
	}
	set, err := FromUpload(mustPNG(t, src))
	if err != nil {
		t.Fatalf("FromUpload: %v", err)
	}
	if !set.Valid() {
		t.Fatal("FromUpload set not valid")
	}
	small, err := png.Decode(bytes.NewReader(set.Small))
	if err != nil {
		t.Fatalf("decode small: %v", err)
	}
	if small.Bounds().Dx() != 64 || small.Bounds().Dy() != 64 {
		t.Fatalf("small = %v, want 64x64", small.Bounds())
	}
	large, err := png.Decode(bytes.NewReader(set.Large))
	if err != nil {
		t.Fatalf("decode large: %v", err)
	}
	if large.Bounds().Dx() != 256 || large.Bounds().Dy() != 256 {
		t.Fatalf("large = %v, want 256x256", large.Bounds())
	}
	if _, err := FromUpload([]byte("this is not an image")); err == nil {
		t.Fatal("garbage upload accepted")
	} else if !strings.Contains(err.Error(), domain.ErrValidation.Error()) {
		t.Fatalf("error %v does not wrap ErrValidation", err)
	}
}

func TestSaveGetRoundtrip(t *testing.T) {
	dir := t.TempDir()
	p := New(dir, Options{Fetch: func(string) ([]byte, error) { return nil, domain.ErrNotFound }})
	set := FromText("Test", "")
	if !set.Valid() {
		t.Fatal("FromText invalid")
	}
	if err := p.Save("jellyfin", set); err != nil {
		t.Fatalf("Save: %v", err)
	}
	small, ok := p.Get("jellyfin", SizeSmall)
	if !ok || !bytes.Equal(small, set.Small) {
		t.Fatal("Get small mismatch")
	}
	large, ok := p.Get("jellyfin", SizeLarge)
	if !ok || !bytes.Equal(large, set.Large) {
		t.Fatal("Get large mismatch")
	}
	if _, ok := p.Get("jellyfin", 999); ok {
		t.Fatal("Get unknown size should fail")
	}
}

func TestResolve(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 10, 10))
	for y := 0; y < 10; y++ {
		for x := 0; x < 10; x++ {
			src.SetRGBA(x, y, color.RGBA{R: 200, G: 60, B: 30, A: 255})
		}
	}
	pngBytes := mustPNG(t, src)

	t.Run("mirror", func(t *testing.T) {
		var requested []string
		p := New(t.TempDir(), Options{AllowRemote: true, Fetch: func(url string) ([]byte, error) {
			requested = append(requested, url)
			return pngBytes, nil
		}})
		set, source, err := p.Resolve(ResolveInput{Image: "linuxserver/qbittorrent:latest", DisplayName: "qBittorrent"})
		if err != nil {
			t.Fatalf("Resolve: %v", err)
		}
		if !strings.HasPrefix(source, "mirror:") {
			t.Fatalf("source = %q, want mirror prefix", source)
		}
		if !set.Valid() {
			t.Fatal("mirror set invalid")
		}
		if len(requested) == 0 || !strings.Contains(requested[0], "qbittorrent") {
			t.Fatalf("first request %v, want qbittorrent template", requested)
		}
	})

	t.Run("fetch error falls back to text", func(t *testing.T) {
		p := New(t.TempDir(), Options{AllowRemote: true, Fetch: func(string) ([]byte, error) {
			return nil, domain.ErrNotFound
		}})
		set, source, err := p.Resolve(ResolveInput{Image: "some/service:1", DisplayName: "Service", TargetURL: "https://example.com", Running: true})
		if err != nil {
			t.Fatalf("Resolve: %v", err)
		}
		if source != "text" {
			t.Fatalf("source = %q, want text", source)
		}
		if !set.Valid() {
			t.Fatal("text set invalid")
		}
	})

	t.Run("no remote", func(t *testing.T) {
		calls := 0
		p := New(t.TempDir(), Options{Fetch: func(string) ([]byte, error) {
			calls++
			return nil, domain.ErrNotFound
		}})
		_, source, err := p.Resolve(ResolveInput{Image: "jellyfin/jellyfin:latest", DisplayName: "Jellyfin", TargetURL: "https://example.com", Running: true})
		if err != nil {
			t.Fatalf("Resolve: %v", err)
		}
		if source != "text" {
			t.Fatalf("source = %q, want text", source)
		}
		// AllowRemote only gates the mirror; the site favicon still runs
		// (5 root-convention candidates are tried).
		if calls != 5 {
			t.Fatalf("fetch called %d times with AllowRemote=false, want 5 favicon candidates", calls)
		}
	})
}

func TestFetchFavicon(t *testing.T) {
	icon := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			icon.SetRGBA(x, y, color.RGBA{R: 0x20, G: 0x40, B: 0x80, A: 255})
		}
	}
	iconPNG := mustPNG(t, icon)
	var requested []string
	fetch := func(url string) ([]byte, error) {
		requested = append(requested, url)
		if len(requested) == 1 {
			return []byte("<!DOCTYPE html><html><head><link rel=\"icon\" href=\"/static/logo.png\"></head></html>"), nil
		}
		return iconPNG, nil
	}
	img, err := FetchFavicon("https://example.com/app/", fetch, false)
	if err != nil {
		t.Fatalf("FetchFavicon: %v", err)
	}
	if img.Bounds().Dx() != 8 || img.Bounds().Dy() != 8 {
		t.Fatalf("icon bounds = %v, want 8x8", img.Bounds())
	}
	if len(requested) != 2 {
		t.Fatalf("requests = %v, want 2", requested)
	}
	if !strings.HasSuffix(requested[1], "/static/logo.png") {
		t.Fatalf("icon url = %q, want base + /static/logo.png", requested[1])
	}
}

func TestDecodeICO(t *testing.T) {
	w, h := 16, 16
	stride := w * 4
	dib := make([]byte, 40+stride*h)
	binary.LittleEndian.PutUint32(dib[0:4], 40)
	binary.LittleEndian.PutUint32(dib[4:8], uint32(w))
	binary.LittleEndian.PutUint32(dib[8:12], uint32(h*2))
	binary.LittleEndian.PutUint16(dib[12:14], 1)
	binary.LittleEndian.PutUint16(dib[14:16], 32)
	for y := 0; y < h; y++ {
		row := 40 + y*stride
		for x := 0; x < w; x++ {
			// Bottom-up rows: source row y maps to image row h-1-y.
			dib[row+x*4+0] = 0x10
			dib[row+x*4+1] = 0x20
			dib[row+x*4+2] = 0x30
			dib[row+x*4+3] = 0xFF
		}
	}
	ico := make([]byte, 0, 6+16+len(dib))
	ico = append(ico, 0, 0, 1, 0)
	count := make([]byte, 2)
	binary.LittleEndian.PutUint16(count, 1)
	ico = append(ico, count...)
	entry := make([]byte, 16)
	entry[0] = byte(w)
	entry[1] = byte(h)
	binary.LittleEndian.PutUint16(entry[6:8], 32)
	binary.LittleEndian.PutUint32(entry[8:12], uint32(len(dib)))
	binary.LittleEndian.PutUint32(entry[12:16], 22)
	ico = append(ico, entry...)
	ico = append(ico, dib...)

	img, err := decodeICO(ico)
	if err != nil {
		t.Fatalf("decodeICO: %v", err)
	}
	rgba, ok := img.(*image.RGBA)
	if !ok {
		t.Fatalf("decoded %T, want *image.RGBA", img)
	}
	if rgba.Bounds().Dx() != w || rgba.Bounds().Dy() != h {
		t.Fatalf("bounds = %v, want %dx%d", rgba.Bounds(), w, h)
	}
	c := rgba.RGBAAt(5, 5)
	if c.R != 0x30 || c.G != 0x20 || c.B != 0x10 || c.A != 0xFF {
		t.Fatalf("pixel(5,5) = %v, want {48,32,16,255}", c)
	}
}

func TestResize(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for y := 0; y < 4; y++ {
		for x := 0; x < 4; x++ {
			src.SetRGBA(x, y, color.RGBA{R: uint8(x * 60), G: uint8(y * 60), B: 0x80, A: 255})
		}
	}
	dst := Resize(src, 2, 2)
	if dst.Bounds().Dx() != 2 || dst.Bounds().Dy() != 2 {
		t.Fatalf("bounds = %v, want 2x2", dst.Bounds())
	}
}

func TestRenderTextIconHanGlyph(t *testing.T) {
	for _, size := range []int{SizeSmall, SizeLarge} {
		rect := image.Rect(0, 0, size, size)
		first := image.NewRGBA(rect)
		second := image.NewRGBA(rect)
		drawGlyph(first, '路', size)
		drawGlyph(second, '由', size)
		if bytes.Equal(first.Pix, second.Pix) || !drawHanGlyph(image.NewRGBA(rect), '路', size) {
			t.Fatalf("size %d: expected distinct Han glyphs for 路 and 由", size)
		}
		foreground := 0
		for y := range size {
			for x := range size {
				if first.RGBAAt(x, y).A > 0 {
					foreground++
				}
			}
		}
		if foreground == 0 || foreground > size*size/3 {
			t.Fatalf("size %d: unexpected glyph foreground coverage %d", size, foreground)
		}
	}
}

func TestRenderTextIconUnknownGlyph(t *testing.T) {
	rect := image.Rect(0, 0, SizeSmall, SizeSmall)
	unknown := image.NewRGBA(rect)
	fallback := image.NewRGBA(rect)
	drawGlyph(unknown, '🧪', SizeSmall)
	drawGlyph(fallback, '?', SizeSmall)
	if !bytes.Equal(unknown.Pix, fallback.Pix) {
		t.Fatal("unsupported character should use the question mark glyph")
	}
}

// TestImageKeywordsPrivateRegistryPort: the tag cut must look at the last
// path segment only, so a registry port never truncates the name.
func TestImageKeywordsPrivateRegistryPort(t *testing.T) {
	got := ImageKeywords("192.168.1.10:5000/org/jellyfin:latest")
	if len(got) == 0 || got[0] != "jellyfin" {
		t.Fatalf("ImageKeywords = %v, want jellyfin first", got)
	}
	for _, k := range got {
		if strings.Contains(k, "192.168") || strings.Contains(k, "5000") {
			t.Errorf("registry host/port leaked into candidates: %v", got)
		}
	}
	if !HasMirrorAlias("192.168.1.10:5000/org/jellyfin:latest") {
		t.Error("jellyfin alias not detected through private registry")
	}
}

// TestImageKeywordsNoBlindPrefix: docker-proxy must not become docker.
func TestImageKeywordsNoBlindPrefix(t *testing.T) {
	for _, raw := range []string{"docker-proxy:latest", "open-webui:latest", "home-box:latest", "bili-sync-rs:latest"} {
		got := ImageKeywords(raw)
		if len(got) == 0 {
			t.Fatalf("ImageKeywords(%q) empty", raw)
		}
		first := got[0]
		bad := strings.SplitN(first, "-", 2)[0]
		for _, k := range got {
			if k == bad && bad != first {
				t.Errorf("ImageKeywords(%q) contains blind prefix %q: %v", raw, bad, got)
			}
		}
	}
	// bili-sync-rs strips the explicit -rs suffix as a secondary candidate.
	got := ImageKeywords("bili-sync-rs:latest")
	found := false
	for _, k := range got {
		if k == "bili-sync" {
			found = true
		}
	}
	if !found {
		t.Errorf("bili-sync-rs candidates %v missing bili-sync", got)
	}
	if got[0] != "bili-sync-rs" {
		t.Errorf("first candidate = %q, want full name", got[0])
	}
}

// TestFetchFavicon401Fallback: a failing homepage must not abort the
// lookup - the root /favicon.ico convention still runs.
func TestFetchFavicon401Fallback(t *testing.T) {
	icon := image.NewRGBA(image.Rect(0, 0, 8, 8))
	iconPNG := mustPNG(t, icon)
	var requested []string
	fetch := func(url string) ([]byte, error) {
		requested = append(requested, url)
		if strings.HasSuffix(url, "/favicon.ico") {
			return iconPNG, nil
		}
		return []byte("Unauthorized"), nil
	}
	img, err := FetchFavicon("http://192.168.1.5:8096/", fetch, false)
	if err != nil {
		t.Fatalf("FetchFavicon: %v", err)
	}
	if img.Bounds().Dx() != 8 {
		t.Fatalf("bounds = %v", img.Bounds())
	}
	if len(requested) == 0 || !strings.HasSuffix(requested[len(requested)-1], "/favicon.ico") {
		t.Fatalf("requests %v, want favicon.ico last", requested)
	}
}

// TestFetchFaviconCaseInsensitiveSVGSkip: uppercase LINK REL=ICON parses,
// .svg candidates are skipped, and the apple-touch-icon PNG wins.
func TestFetchFaviconCaseInsensitiveSVGSkip(t *testing.T) {
	icon := image.NewRGBA(image.Rect(0, 0, 180, 180))
	iconPNG := mustPNG(t, icon)
	var requested []string
	fetch := func(url string) ([]byte, error) {
		requested = append(requested, url)
		if strings.HasSuffix(url, "/") {
			return []byte("<!doctype html><HEAD><LINK REL=ICON HREF=/icon.svg><LINK REL=APPLE-TOUCH-ICON HREF=/touch.png></HEAD>"), nil
		}
		if strings.HasSuffix(url, ".svg") {
			return nil, errors.New("svg should have been skipped")
		}
		return iconPNG, nil
	}
	img, err := FetchFavicon("http://example.com/", fetch, false)
	if err != nil {
		t.Fatalf("FetchFavicon: %v", err)
	}
	if img.Bounds().Dx() != 180 {
		t.Fatalf("bounds = %v, want the touch icon", img.Bounds())
	}
	for _, u := range requested {
		if strings.HasSuffix(u, ".svg") {
			t.Errorf("svg candidate was requested: %v", requested)
		}
	}
}

// TestFetchFaviconDataURI: inline data:image payloads decode directly.
func TestFetchFaviconDataURI(t *testing.T) {
	icon := image.NewRGBA(image.Rect(0, 0, 32, 32))
	iconPNG := mustPNG(t, icon)
	page := "<html><head><link rel=\"icon\" href=\"data:image/png;base64," + base64.StdEncoding.EncodeToString(iconPNG) + "\"></head></html>"
	fetch := func(url string) ([]byte, error) {
		return []byte(page), nil
	}
	img, err := FetchFavicon("http://example.com/", fetch, false)
	if err != nil {
		t.Fatalf("FetchFavicon: %v", err)
	}
	if img.Bounds().Dx() != 32 {
		t.Fatalf("bounds = %v", img.Bounds())
	}
}

// TestResolveFaviconPriority: a running container with a local probe URL
// gets its favicon before the mirror is consulted.
func TestResolveFaviconPriority(t *testing.T) {
	icon := image.NewRGBA(image.Rect(0, 0, 64, 64))
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			icon.SetRGBA(x, y, color.RGBA{R: 30, G: 120, B: 220, A: 255})
		}
	}
	iconPNG := mustPNG(t, icon)
	var requested []string
	p := New(t.TempDir(), Options{AllowRemote: true, Fetch: func(url string) ([]byte, error) {
		requested = append(requested, url)
		if strings.Contains(url, "127.0.0.1") {
			return iconPNG, nil
		}
		return nil, errors.New("nope")
	}})
	set, source, err := p.Resolve(ResolveInput{
		Image:       "unknown-app:1",
		DisplayName: "App",
		LocalURL:    "http://127.0.0.1:8096/",
		TargetURL:   "http://192.168.1.20:8096/",
		Running:     true,
	})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if source != "favicon" {
		t.Fatalf("source = %q, want favicon", source)
	}
	if !set.Valid() {
		t.Fatal("set invalid")
	}
	if len(requested) == 0 || !strings.Contains(requested[0], "127.0.0.1") {
		t.Fatalf("first request %v, want the local probe", requested)
	}
}

// TestResizeKeepsHorizontalDetail: a two-tone 256x256 source (left red,
// right blue) must survive the downscale with both halves visible. The
// historic parameter swap (dstW/srcW) cropped everything to the left edge.
func TestResizeKeepsHorizontalDetail(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 256, 256))
	for y := 0; y < 256; y++ {
		for x := 0; x < 256; x++ {
			if x < 128 {
				src.SetRGBA(x, y, color.RGBA{R: 255, G: 0, B: 0, A: 255})
			} else {
				src.SetRGBA(x, y, color.RGBA{R: 0, G: 0, B: 255, A: 255})
			}
		}
	}
	out := Resize(src, 64, 64)
	if out.Bounds().Dx() != 64 || out.Bounds().Dy() != 64 {
		t.Fatalf("bounds = %v, want 64x64", out.Bounds())
	}
	leftRed, leftBlue := 0, 0
	rightRed, rightBlue := 0, 0
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			c := out.At(x, y).(color.RGBA)
			red := int(c.R) > 2*int(c.B)
			blue := int(c.B) > 2*int(c.R)
			if x < 32 {
				if red {
					leftRed++
				}
			} else {
				if blue {
					rightBlue++
				}
			}
			_ = leftBlue
			_ = rightRed
		}
	}
	if leftRed < 32*64*9/10 {
		t.Errorf("left half lost red pixels: only %d red of 2048", leftRed)
	}
	if rightBlue < 32*64*9/10 {
		t.Errorf("right half lost blue pixels: only %d blue of 2048", rightBlue)
	}
}

// TestResizeContainWideLogo: a 512x256 wide logo fits a 64x64 canvas
// without stretching - full width used, vertical bars centered.
func TestResizeContainWideLogo(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 512, 256))
	for y := 0; y < 256; y++ {
		for x := 0; x < 512; x++ {
			src.SetRGBA(x, y, color.RGBA{R: 0, G: 200, B: 0, A: 255})
		}
	}
	out := Resize(src, 64, 64)
	// The fitted image is 64x32 centered vertically: top rows transparent.
	top := out.At(32, 2).(color.RGBA)
	if top.A != 0 {
		t.Errorf("top band should be transparent canvas, got %+v", top)
	}
	middle := out.At(32, 32).(color.RGBA)
	if middle.A == 0 || middle.G < 100 {
		t.Errorf("middle band should carry the logo, got %+v", middle)
	}
}

// TestIsVisuallyEmptyBlocksBlankIcons: a fully transparent image must be
// rejected so blank favicons never render as invisible tiles.
func TestIsVisuallyEmptyBlocksBlankIcons(t *testing.T) {
	blank := image.NewRGBA(image.Rect(0, 0, 64, 64))
	if !isVisuallyEmpty(blank) {
		t.Error("fully transparent image should be visually empty")
	}
	// A real logo: mostly opaque pixels.
	logo := image.NewRGBA(image.Rect(0, 0, 64, 64))
	for y := 16; y < 48; y++ {
		for x := 16; x < 48; x++ {
			logo.SetRGBA(x, y, color.RGBA{R: 255, G: 0, B: 0, A: 255})
		}
	}
	if isVisuallyEmpty(logo) {
		t.Error("solid logo should not be visually empty")
	}
	// A mostly-transparent image with a speck is still empty (< 1%).
	speck := image.NewRGBA(image.Rect(0, 0, 256, 256))
	speck.SetRGBA(128, 128, color.RGBA{R: 255, A: 255})
	if !isVisuallyEmpty(speck) {
		t.Error("one opaque pixel in 65536 should count as visually empty")
	}
}

// TestAliasForNewNASImages locks in the extended alias table.
func TestAliasForNewNASImages(t *testing.T) {
	for _, name := range []string{"nocobase", "freshrss", "duplicati", "phpmyadmin", "easytier", "frp", "frpc", "frps", "taosync"} {
		if AliasFor(name) == "" {
			t.Errorf("AliasFor(%q) missing from the alias table", name)
		}
	}
	if AliasFor("frpc") != "frp" || AliasFor("frps") != "frp" {
		t.Error("frpc/frps should map to the frp icon")
	}
}
