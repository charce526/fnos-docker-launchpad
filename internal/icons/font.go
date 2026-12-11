package icons

import (
	"crypto/sha256"
	"image"
	"image/color"
	"math"
	"strings"
)

// glyph5x7 is an embedded 5x7 bitmap font covering capital letters, digits
// and a few symbols. Icons must render without any font file or image
// library on the host, so the shapes are written straight into the source.
// '#' marks a foreground pixel, everything else is background.
var glyph5x7 = map[rune][]string{
	'A': {".###.", "#...#", "#...#", "#####", "#...#", "#...#", "#...#"},
	'B': {"####.", "#...#", "#...#", "####.", "#...#", "#...#", "####."},
	'C': {".###.", "#...#", "#....", "#....", "#....", "#...#", ".###."},
	'D': {"####.", "#...#", "#...#", "#...#", "#...#", "#...#", "####."},
	'E': {"#####", "#....", "#....", "####.", "#....", "#....", "#####"},
	'F': {"#####", "#....", "#....", "####.", "#....", "#....", "#...."},
	'G': {".###.", "#...#", "#....", "#.###", "#...#", "#...#", ".###."},
	'H': {"#...#", "#...#", "#...#", "#####", "#...#", "#...#", "#...#"},
	'I': {"#####", "..#..", "..#..", "..#..", "..#..", "..#..", "#####"},
	'J': {"..###", "...#.", "...#.", "...#.", "...#.", "#..#.", ".##.."},
	'K': {"#...#", "#..#.", "#.#..", "##...", "#.#..", "#..#.", "#...#"},
	'L': {"#....", "#....", "#....", "#....", "#....", "#....", "#####"},
	'M': {"#...#", "##.##", "#.#.#", "#...#", "#...#", "#...#", "#...#"},
	'N': {"#...#", "##..#", "#.#.#", "#..##", "#...#", "#...#", "#...#"},
	'O': {".###.", "#...#", "#...#", "#...#", "#...#", "#...#", ".###."},
	'P': {"####.", "#...#", "#...#", "####.", "#....", "#....", "#...."},
	'Q': {".###.", "#...#", "#...#", "#...#", "#.#.#", "#..#.", ".##.#"},
	'R': {"####.", "#...#", "#...#", "####.", "#.#..", "#..#.", "#...#"},
	'S': {".####", "#....", "#....", ".###.", "....#", "....#", "####."},
	'T': {"#####", "..#..", "..#..", "..#..", "..#..", "..#..", "..#.."},
	'U': {"#...#", "#...#", "#...#", "#...#", "#...#", "#...#", ".###."},
	'V': {"#...#", "#...#", "#...#", "#...#", "#...#", ".#.#.", "..#.."},
	'W': {"#...#", "#...#", "#...#", "#.#.#", "#.#.#", "##.##", "#...#"},
	'X': {"#...#", "#...#", ".#.#.", "..#..", ".#.#.", "#...#", "#...#"},
	'Y': {"#...#", "#...#", ".#.#.", "..#..", "..#..", "..#..", "..#.."},
	'Z': {"#####", "....#", "...#.", "..#..", ".#...", "#....", "#####"},
	'0': {".###.", "#...#", "#..##", "#.#.#", "##..#", "#...#", ".###."},
	'1': {"..#..", ".##..", "..#..", "..#..", "..#..", "..#..", ".###."},
	'2': {".###.", "#...#", "....#", "...#.", "..#..", ".#...", "#####"},
	'3': {"#####", "...#.", "..#..", "...#.", "....#", "#...#", ".###."},
	'4': {"...#.", "..##.", ".#.#.", "#..#.", "#####", "...#.", "...#."},
	'5': {"#####", "#....", "####.", "....#", "....#", "#...#", ".###."},
	'6': {"..##.", ".#...", "#....", "####.", "#...#", "#...#", ".###."},
	'7': {"#####", "....#", "...#.", "..#..", ".#...", ".#...", ".#..."},
	'8': {".###.", "#...#", "#...#", ".###.", "#...#", "#...#", ".###."},
	'9': {".###.", "#...#", "#...#", ".####", "....#", "...#.", ".##.."},
	'+': {".....", "..#..", "..#..", "#####", "..#..", "..#..", "....."},
	'-': {".....", ".....", ".....", "#####", ".....", ".....", "....."},
	'.': {".....", ".....", ".....", ".....", ".....", ".##..", ".##.."},
	'_': {".....", ".....", ".....", ".....", ".....", ".....", "#####"},
	'?': {".###.", "#...#", "....#", "...#.", "..#..", ".....", "..#.."},
}

const (
	glyphWidth   = 5
	glyphHeight  = 7
	glyphSpacing = 1
)

// textPalettes holds top/bottom gradient pairs; the sha256 of the text picks
// one so the same name always renders with the same colors.
var textPalettes = [][2]color.RGBA{
	{rgba(0x5B, 0x8D, 0xEF), rgba(0x2B, 0x5C, 0xC7)},
	{rgba(0x5E, 0xC2, 0xD0), rgba(0x2E, 0x8B, 0x9C)},
	{rgba(0x7C, 0x6C, 0xF0), rgba(0x51, 0x3F, 0xC0)},
	{rgba(0x48, 0xC7, 0x8A), rgba(0x27, 0x9A, 0x63)},
	{rgba(0xF2, 0xA5, 0x41), rgba(0xC7, 0x7B, 0x1F)},
	{rgba(0xE8, 0x6A, 0x6A), rgba(0xB5, 0x3C, 0x3C)},
	{rgba(0x64, 0x74, 0x8B), rgba(0x3D, 0x47, 0x5C)},
	{rgba(0xE8, 0x7C, 0xB5), rgba(0xB5, 0x4C, 0x88)},
}

func rgba(r, g, b byte) color.RGBA { return color.RGBA{R: r, G: g, B: b, A: 0xFF} }

func gradientFor(text string) (color.RGBA, color.RGBA) {
	sum := sha256.Sum256([]byte(text))
	pair := textPalettes[int(sum[0])%len(textPalettes)]
	return pair[0], pair[1]
}

// RenderTextIcon draws a gradient rounded-rect tile with the first glyph of
// text in opaque white, scaled so the glyph height is about 62% of size.
func RenderTextIcon(text string, size int) image.Image {
	if size <= 0 {
		size = SizeLarge
	}
	text = strings.TrimSpace(text)
	if text == "" {
		text = "D"
	}
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	hw := float64(size)/2 - float64(size)*0.03
	radius := float64(size) * 0.22
	center := float64(size) / 2
	top, bottom := gradientFor(text)
	for y := 0; y < size; y++ {
		t := 0.0
		if size > 1 {
			t = float64(y) / float64(size-1)
		}
		row := blendColor(top, bottom, t)
		for x := 0; x < size; x++ {
			cov := roundRectCoverage(float64(x), float64(y), center, center, hw, hw, radius)
			if cov <= 0 {
				continue
			}
			img.SetRGBA(x, y, color.RGBA{R: row.R, G: row.G, B: row.B, A: uint8(cov*255 + 0.5)})
		}
	}
	drawGlyph(img, firstGlyphRune(text), size)
	return img
}

// firstGlyphRune picks the rune to draw: the first character of the
// uppercased text.
func firstGlyphRune(text string) rune {
	for _, r := range strings.ToUpper(strings.TrimSpace(text)) {
		return r
	}
	return 'D'
}

// drawGlyph centers a bitmap character or a Han glyph on the tile.
func drawGlyph(img *image.RGBA, r rune, size int) {
	scale := int(float64(size)*0.62/glyphHeight + 0.5)
	if scale < 1 {
		scale = 1
	}
	w := glyphWidth * scale
	h := glyphHeight * scale
	x0 := (size - w) / 2
	y0 := (size - h) / 2
	fg := color.RGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF}
	rows, ok := glyph5x7[r]
	if !ok {
		if drawHanGlyph(img, r, size) {
			return
		}
		rows = glyph5x7['?']
	}
	for gy, row := range rows {
		for gx, ch := range row {
			if ch != '#' {
				continue
			}
			px := x0 + gx*scale
			py := y0 + gy*scale
			for dy := 0; dy < scale; dy++ {
				for dx := 0; dx < scale; dx++ {
					putOpaque(img, px+dx, py+dy, fg)
				}
			}
		}
	}
}

func putOpaque(img *image.RGBA, x, y int, c color.RGBA) {
	if x < 0 || y < 0 || x >= img.Bounds().Dx() || y >= img.Bounds().Dy() {
		return
	}
	img.SetRGBA(x, y, c)
}

// blendColor mixes two opaque colors.
func blendColor(a, b color.RGBA, t float64) color.RGBA {
	return color.RGBA{
		R: uint8(float64(a.R)*(1-t) + float64(b.R)*t + 0.5),
		G: uint8(float64(a.G)*(1-t) + float64(b.G)*t + 0.5),
		B: uint8(float64(a.B)*(1-t) + float64(b.B)*t + 0.5),
		A: 0xFF,
	}
}

// roundRectSDF is the signed distance field of a rounded rectangle:
// negative inside, positive outside.
func roundRectSDF(px, py, cx, cy, hw, hh, r float64) float64 {
	dx := math.Abs(px-cx) - (hw - r)
	dy := math.Abs(py-cy) - (hh - r)
	if dx < 0 {
		dx = 0
	}
	if dy < 0 {
		dy = 0
	}
	outside := math.Hypot(dx, dy)
	inside := math.Min(math.Max(math.Abs(px-cx)-(hw-r), math.Abs(py-cy)-(hh-r)), 0)
	return outside + inside - r
}

// coverage turns an SDF value into a 0..1 antialiasing coverage.
func coverage(sdf float64) float64 {
	v := 0.5 - sdf
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func roundRectCoverage(px, py, cx, cy, hw, hh, r float64) float64 {
	return coverage(roundRectSDF(px, py, cx, cy, hw, hh, r))
}
