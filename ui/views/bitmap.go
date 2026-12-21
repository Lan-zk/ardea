package views

import (
	"bytes"
	"fmt"
	"image/png"
	"sync/atomic"

	"github.com/vivaui/viva/gfx"
)

var pageBitmapSeq atomic.Uint64

// DecodePNGToBitmap decodes PNG bytes into a premultiplied BGRA gfx.Bitmap.
// It returns an error for empty or malformed data instead of passing an empty
// bitmap to v.Image, which would crash the render loop.
func DecodePNGToBitmap(data []byte) (gfx.Bitmap, error) {
	if len(data) == 0 {
		return gfx.Bitmap{}, fmt.Errorf("views: empty PNG data")
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return gfx.Bitmap{}, fmt.Errorf("views: decode PNG: %w", err)
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return gfx.Bitmap{}, fmt.Errorf("views: PNG has invalid dimensions %dx%d", w, h)
	}
	pix := make([]byte, w*h*4)
	for y := 0; y < h; y++ {
		row := y * w * 4
		for x := 0; x < w; x++ {
			cr, cg, cb, ca := img.At(b.Min.X+x, b.Min.Y+y).RGBA()
			off := row + x*4
			pix[off+0] = byte(cb >> 8)
			pix[off+1] = byte(cg >> 8)
			pix[off+2] = byte(cr >> 8)
			pix[off+3] = byte(ca >> 8)
		}
	}
	return gfx.Bitmap{
		Pix:     pix,
		Width:   w,
		Height:  h,
		Stride:  w * 4,
		ID:      1<<60 | (pageBitmapSeq.Add(1) + 1024),
		Version: 1,
	}, nil
}

// BitmapValid reports whether b can be safely handed to v.Image.
func BitmapValid(b gfx.Bitmap) bool {
	if b.Width <= 0 || b.Height <= 0 || b.Stride < b.Width*4 || len(b.Pix) == 0 {
		return false
	}
	return len(b.Pix) >= b.Stride*b.Height
}
