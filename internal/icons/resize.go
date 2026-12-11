package icons

import (
	"image"
	"image/color"
	"image/draw"
	"math"
)

// sharpenMinRatio is the minimum downscale ratio before sharpening kicks
// in: below 2x little detail is lost and sharpening only amplifies noise.
const sharpenMinRatio = 2

// sharpenAmount is the mild 3x3 unsharp strength. 0.20 was tuned so edges
// come back crisp without dirty halos on semi-transparent borders.
const sharpenAmount = 0.20

// Resize scales src to w x h. Non-square sources are contain-fitted on a
// transparent square canvas (never stretched), downscales use exact area
// averaging in premultiplied alpha space, upscales use bilinear
// interpolation. Equal sizes return the padded source untouched.
//
// Every icon in the pipeline funnels through here: favicons are commonly
// 512-2048 px and must come out sharp at 64 / 256.
func Resize(src image.Image, w, h int) image.Image {
	if w <= 0 || h <= 0 {
		return image.NewRGBA(image.Rect(0, 0, 1, 1))
	}
	square := PadToSquare(src)
	sw, sh := square.Bounds().Dx(), square.Bounds().Dy()
	if sw == w && sh == h {
		// Identity: skip the premultiply round-trip, uint8 conversion adds
		// +/-1 error to what should be an exact copy.
		return square
	}
	if sw >= w && sh >= h {
		out := ResizeArea(square, w, h)
		if sw >= w*sharpenMinRatio || sh >= h*sharpenMinRatio {
			return sharpenPremultiplied(out, sharpenAmount)
		}
		return out
	}
	return ResizeBilinear(square, w, h)
}

// PadToSquare centers any image on a transparent square canvas so it is
// never distorted by aspect-mismatched scaling.
func PadToSquare(src image.Image) *image.RGBA {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	side := w
	if h > side {
		side = h
	}
	if side <= 0 {
		side = 1
	}
	dst := image.NewRGBA(image.Rect(0, 0, side, side))
	offset := image.Pt((side-w)/2, (side-h)/2)
	draw.Draw(dst, image.Rect(offset.X, offset.Y, offset.X+w, offset.Y+h), src, b.Min, draw.Src)
	return dst
}

// ResizeArea shrinks with exact area averaging: every source pixel is
// weighted by the area it shares with the output pixel. Bilinear would
// sample only 4 points and lose 99% of the source on a 32x shrink.
// Colors accumulate in premultiplied alpha space so transparent black
// never bleeds a dirty fringe into icon edges.
func ResizeArea(src image.Image, dstW, dstH int) *image.RGBA {
	if dstW <= 0 || dstH <= 0 {
		return image.NewRGBA(image.Rect(0, 0, 1, 1))
	}
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	if sw == 0 || sh == 0 {
		return image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	}
	srcRGBA := image.NewRGBA(image.Rect(0, 0, sw, sh))
	draw.Draw(srcRGBA, srcRGBA.Bounds(), src, sb.Min, draw.Src)
	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	stepX := float64(sw) / float64(dstW)
	stepY := float64(sh) / float64(dstH)
	for y := 0; y < dstH; y++ {
		top := float64(y) * stepY
		bottom := top + stepY
		sy0, sy1 := int(top), int(math.Ceil(bottom))
		for x := 0; x < dstW; x++ {
			left := float64(x) * stepX
			right := left + stepX
			sx0, sx1 := int(left), int(math.Ceil(right))
			var sumR, sumG, sumB, sumA, sumW float64
			for sy := sy0; sy < sy1 && sy < sh; sy++ {
				cy := math.Min(bottom, float64(sy+1)) - math.Max(top, float64(sy))
				if cy <= 0 {
					continue
				}
				for sx := sx0; sx < sx1 && sx < sw; sx++ {
					cx := math.Min(right, float64(sx+1)) - math.Max(left, float64(sx))
					if cx <= 0 {
						continue
					}
					w := cx * cy
					c := srcRGBA.RGBAAt(sx, sy)
					a := float64(c.A) / 255
					sumR += float64(c.R) * a * w
					sumG += float64(c.G) * a * w
					sumB += float64(c.B) * a * w
					sumA += a * w
					sumW += w
				}
			}
			if sumW == 0 || sumA == 0 {
				// Fully transparent cell: stay transparent, never invent a
				// color.
				continue
			}
			dst.SetRGBA(x, y, color.RGBA{
				R: clampByte(sumR / sumA),
				G: clampByte(sumG / sumA),
				B: clampByte(sumB / sumA),
				A: clampByte(sumA / sumW * 255),
			})
		}
	}
	return dst
}

// sharpenPremultiplied applies a mild 3x3 Laplacian in premultiplied
// alpha space. Only colors are sharpened - alpha stays untouched so the
// anti-aliased silhouette is preserved.
func sharpenPremultiplied(src *image.RGBA, amount float64) *image.RGBA {
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	if w < 3 || h < 3 || amount <= 0 {
		return src
	}
	kernel := [9]float64{0, -1, 0, -1, 5, -1, 0, -1, 0}
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			center := premultiplied(src.RGBAAt(x, y))
			var r, g, b float64
			i := 0
			for dy := -1; dy <= 1; dy++ {
				for dx := -1; dx <= 1; dx++ {
					s := premultiplied(src.RGBAAt(clampInt(x+dx, 0, w-1), clampInt(y+dy, 0, h-1)))
					r += s.r * kernel[i]
					g += s.g * kernel[i]
					b += s.b * kernel[i]
					i++
				}
			}
			out.SetRGBA(x, y, unpremultiply(premul{
				r: center.r*(1-amount) + r*amount,
				g: center.g*(1-amount) + g*amount,
				b: center.b*(1-amount) + b*amount,
				a: center.a,
			}))
		}
	}
	return out
}

// ResizeBilinear upscales with premultiplied bilinear interpolation.
// Suitable only for growth; large shrinks must use ResizeArea.
func ResizeBilinear(src image.Image, dstW, dstH int) *image.RGBA {
	if dstW <= 0 || dstH <= 0 {
		return image.NewRGBA(image.Rect(0, 0, 1, 1))
	}
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	if sw == 0 || sh == 0 {
		return image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	}
	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	srcRGBA := image.NewRGBA(image.Rect(0, 0, sw, sh))
	draw.Draw(srcRGBA, srcRGBA.Bounds(), src, sb.Min, draw.Src)
	scaleX := float64(sw) / float64(dstW)
	scaleY := float64(sh) / float64(dstH)
	for y := 0; y < dstH; y++ {
		fy := (float64(y)+0.5)*scaleY - 0.5
		y0 := int(math.Floor(fy))
		wy := fy - float64(y0)
		y1 := clampInt(y0+1, 0, sh-1)
		y0 = clampInt(y0, 0, sh-1)
		for x := 0; x < dstW; x++ {
			fx := (float64(x)+0.5)*scaleX - 0.5
			x0 := int(math.Floor(fx))
			wx := fx - float64(x0)
			x1 := clampInt(x0+1, 0, sw-1)
			x0 = clampInt(x0, 0, sw-1)
			c00 := premultiplied(srcRGBA.RGBAAt(x0, y0))
			c10 := premultiplied(srcRGBA.RGBAAt(x1, y0))
			c01 := premultiplied(srcRGBA.RGBAAt(x0, y1))
			c11 := premultiplied(srcRGBA.RGBAAt(x1, y1))
			dst.SetRGBA(x, y, unpremultiply(premul{
				r: bilerp(c00.r, c10.r, c01.r, c11.r, wx, wy),
				g: bilerp(c00.g, c10.g, c01.g, c11.g, wx, wy),
				b: bilerp(c00.b, c10.b, c01.b, c11.b, wx, wy),
				a: bilerp(c00.a, c10.a, c01.a, c11.a, wx, wy),
			}))
		}
	}
	return dst
}

func bilerp(c00, c10, c01, c11, wx, wy float64) float64 {
	top := c00*(1-wx) + c10*wx
	bottom := c01*(1-wx) + c11*wx
	return top*(1-wy) + bottom*wy
}

type premul struct{ r, g, b, a float64 }

func premultiplied(c color.RGBA) premul {
	a := float64(c.A)
	return premul{r: float64(c.R) * a / 255, g: float64(c.G) * a / 255, b: float64(c.B) * a / 255, a: a}
}

func unpremultiply(p premul) color.RGBA {
	if p.a <= 0 {
		return color.RGBA{}
	}
	return color.RGBA{
		R: clampByte(p.r * 255 / p.a),
		G: clampByte(p.g * 255 / p.a),
		B: clampByte(p.b * 255 / p.a),
		A: clampByte(p.a),
	}
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func clampByte(v float64) uint8 {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return uint8(v + 0.5)
}
