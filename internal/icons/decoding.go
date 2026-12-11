package icons

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"sort"
)

// decodeImage decodes PNG, JPEG or GIF data, falling back to the ICO
// parser for formats the standard library does not register.
func decodeImage(data []byte) (image.Image, error) {
	if len(data) == 0 {
		return nil, errors.New("icons: empty image data")
	}
	if img, err := png.Decode(bytes.NewReader(data)); err == nil {
		return img, nil
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err == nil {
		return img, nil
	}
	if ico, icoErr := decodeICO(data); icoErr == nil && ico != nil {
		return ico, nil
	}
	return nil, errors.New("icons: unsupported image data")
}

// encodePNG serializes an image as PNG bytes.
func encodePNG(img image.Image) ([]byte, error) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, fmt.Errorf("icons: encode png: %w", err)
	}
	return buf.Bytes(), nil
}

// decodeICO parses an ICO container and returns the LARGEST entry that
// decodes: desktop tiles are rendered at 64 / 256 px, so upscaling a
// 16x16 frame looks muddy when a bigger frame is available.
func decodeICO(data []byte) (image.Image, error) {
	// ICONDIR: reserved(2)=0, type(2)=1 (icon), count(2).
	if len(data) < 6 || data[0] != 0 || data[1] != 0 || data[2] != 1 || data[3] != 0 {
		return nil, errors.New("icons: not an ico file")
	}
	count := int(binary.LittleEndian.Uint16(data[4:6]))
	if count <= 0 {
		return nil, errors.New("icons: empty ico file")
	}
	type entry struct {
		w, h, size, offset int
	}
	entries := make([]entry, 0, count)
	for i := 0; i < count; i++ {
		off := 6 + i*16
		if off+16 > len(data) {
			break
		}
		w, h := int(data[off]), int(data[off+1])
		// A directory byte of 0 means 256 - one byte cannot hold it.
		if w == 0 {
			w = 256
		}
		if h == 0 {
			h = 256
		}
		entries = append(entries, entry{
			w:      w,
			h:      h,
			size:   int(binary.LittleEndian.Uint32(data[off+8 : off+12])),
			offset: int(binary.LittleEndian.Uint32(data[off+12 : off+16])),
		})
	}
	sort.SliceStable(entries, func(i, j int) bool {
		return entries[i].w*entries[i].h > entries[j].w*entries[j].h
	})
	for _, e := range entries {
		if e.offset < 0 || e.offset >= len(data) {
			continue
		}
		end := e.offset + e.size
		if e.size <= 0 || end > len(data) {
			end = len(data)
		}
		if img := decodeICOEntry(data[e.offset:end], e.w, e.h); img != nil {
			return img, nil
		}
	}
	return nil, errors.New("icons: no decodable ico entry")
}

// decodeICOEntry decodes one ICO frame: PNG-compressed frames first,
// then the classic DIB (BITMAPINFOHEADER without the file header).
func decodeICOEntry(blob []byte, w, h int) image.Image {
	if img, err := png.Decode(bytes.NewReader(blob)); err == nil {
		return img
	}
	if img, _, err := image.Decode(bytes.NewReader(blob)); err == nil {
		return img
	}
	return decodeDIB(blob, w, h)
}

// decodeDIB parses the device-independent bitmap embedded in ICO files.
//
// Key trap: the height covers BOTH the pixel rows and the 1-bit AND
// transparency mask. 32 bpp frames carry alpha directly; 24 bpp and
// below need the AND mask (1 = transparent), otherwise legacy icons
// come out with a black halo.
func decodeDIB(b []byte, w, h int) image.Image {
	const headerSize = 40
	if len(b) < headerSize || w <= 0 || h <= 0 {
		return nil
	}
	hdr := int(binary.LittleEndian.Uint32(b[0:4]))
	if hdr < headerSize || hdr > len(b) {
		return nil
	}
	bpp := int(binary.LittleEndian.Uint16(b[14:16]))
	if bpp != 1 && bpp != 4 && bpp != 8 && bpp != 24 && bpp != 32 {
		return nil
	}
	// Only uncompressed and BI_BITFIELDS appear inside ICO files.
	if comp := int(binary.LittleEndian.Uint32(b[16:20])); comp != 0 && comp != 3 {
		return nil
	}

	palCount := 0
	if bpp <= 8 {
		palCount = 1 << bpp
	}
	palBytes := palCount * 4
	pixels := hdr + palBytes
	stride := ((bpp*w + 31) / 32) * 4
	andStride := ((w + 31) / 32) * 4
	if pixels+stride*h > len(b) {
		return nil
	}

	var palette []color.RGBA
	if palCount > 0 {
		if hdr+palBytes > len(b) {
			return nil
		}
		palette = make([]color.RGBA, palCount)
		for i := 0; i < palCount; i++ {
			o := hdr + i*4
			palette[i] = color.RGBA{R: b[o+2], G: b[o+1], B: b[o], A: 255}
		}
	}

	img := image.NewRGBA(image.Rect(0, 0, w, h))
	andBase := pixels + stride*h
	anyAlpha := false

	for y := 0; y < h; y++ {
		// DIB rows are stored bottom-up.
		src := pixels + (h-1-y)*stride
		and := andBase + (h-1-y)*andStride
		for x := 0; x < w; x++ {
			var c color.RGBA
			switch bpp {
			case 32:
				o := src + x*4
				if o+3 >= len(b) {
					return nil
				}
				c = color.RGBA{R: b[o+2], G: b[o+1], B: b[o], A: b[o+3]}
			case 24:
				o := src + x*3
				if o+2 >= len(b) {
					return nil
				}
				c = color.RGBA{R: b[o+2], G: b[o+1], B: b[o], A: 255}
			case 8:
				c = palette[int(b[src+x])]
			case 4:
				v := b[src+x/2]
				idx := int(v >> 4)
				if x%2 == 1 {
					idx = int(v & 0x0f)
				}
				c = palette[idx]
			case 1:
				idx := int((b[src+x/8] >> (7 - uint(x%8))) & 1)
				c = palette[idx]
			}
			// AND mask: 1 = transparent. 32 bpp frames carry their own
			// alpha and skip the mask.
			if bpp != 32 && and+andStride <= len(b) {
				if (b[and+x/8]>>(7-uint(x%8)))&1 == 1 {
					c.A = 0
				}
			}
			if c.A > 0 {
				anyAlpha = true
			}
			img.SetRGBA(x, y, c)
		}
	}

	// Some legacy tools emit all-zero alpha on 32 bpp frames; treat the
	// icon as opaque instead of shipping an invisible tile.
	if bpp == 32 && !anyAlpha {
		for i := 3; i < len(img.Pix); i += 4 {
			img.Pix[i] = 255
		}
	}
	return img
}
