package icons

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"encoding/binary"
	"image"
	"image/draw"
	"io"
	"sort"
	"sync"
)

// Each record starts with a Unicode code point and contains a 2-bit alpha mask.
// The sorted atlas is generated from Noto Sans SC by scripts/build-icon-glyphs.py.
const (
	hanSide       = 40
	hanRecordSize = 4 + hanSide*hanSide/4
)

//go:embed fonts/han.bin.gz
var compressedHan []byte

var hanRecords = sync.OnceValue(func() []byte {
	reader, err := gzip.NewReader(bytes.NewReader(compressedHan))
	if err != nil {
		return nil
	}
	defer reader.Close()
	data, err := io.ReadAll(reader)
	if err != nil || len(data)%hanRecordSize != 0 {
		return nil
	}
	return data
})

func drawHanGlyph(dst *image.RGBA, r rune, size int) bool {
	if r < 0x3400 && r != 0x3007 {
		return false
	}
	data := hanRecords()
	count := len(data) / hanRecordSize
	index := sort.Search(count, func(i int) bool {
		return binary.LittleEndian.Uint32(data[i*hanRecordSize:]) >= uint32(r)
	})
	if index == count || binary.LittleEndian.Uint32(data[index*hanRecordSize:]) != uint32(r) {
		return false
	}
	start := index*hanRecordSize + 4
	mask := image.NewAlpha(image.Rect(0, 0, hanSide, hanSide))
	for i, packed := range data[start : start+hanSide*hanSide/4] {
		for j := 0; j < 4; j++ {
			mask.Pix[4*i+j] = (packed >> (6 - 2*j) & 3) * 85
		}
	}
	side := max(1, int(float64(size)*0.68+0.5))
	offset := (size - side) / 2
	area := image.Rect(offset, offset, offset+side, offset+side)
	draw.DrawMask(dst, area, image.White, image.Point{}, Resize(mask, side, side), image.Point{}, draw.Over)
	return true
}
