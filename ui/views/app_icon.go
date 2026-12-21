package views

import (
	"bytes"
	"image/png"
	"sync"

	"github.com/Lan-zk/ardea/assets"
	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/app/iconpng"
	"github.com/vivaui/viva/gfx"
)

var appIconOnce = sync.OnceValue(func() app.WindowIcon {
	icon, err := iconpng.DecodeFit(assets.Icon, 512)
	if err != nil {
		panic("views: embedded icon.png is invalid: " + err.Error())
	}
	return icon
})

// AppIcon returns the square RGBA WindowIcon used for the macOS Dock (when not
// launched from an .app bundle), Windows taskbar/titlebar, and Linux X11/Wayland.
func AppIcon() app.WindowIcon {
	return appIconOnce()
}

var brandBitmapOnce = sync.OnceValue(func() gfx.Bitmap {
	const targetSize = 128
	img, err := png.Decode(bytes.NewReader(assets.Icon))
	if err != nil {
		panic("views: decode embedded icon.png: " + err.Error())
	}
	b := img.Bounds()
	srcW, srcH := b.Dx(), b.Dy()
	pix := make([]byte, targetSize*targetSize*4)

	for y := 0; y < targetSize; y++ {
		y0 := b.Min.Y + y*srcH/targetSize
		y1 := b.Min.Y + (y+1)*srcH/targetSize
		if y1 <= y0 {
			y1 = y0 + 1
		}
		for x := 0; x < targetSize; x++ {
			x0 := b.Min.X + x*srcW/targetSize
			x1 := b.Min.X + (x+1)*srcW/targetSize
			if x1 <= x0 {
				x1 = x0 + 1
			}
			var sumR, sumG, sumB, sumA, count uint64
			for sy := y0; sy < y1; sy++ {
				for sx := x0; sx < x1; sx++ {
					cr, cg, cb, ca := img.At(sx, sy).RGBA()
					sumR += uint64(cr)
					sumG += uint64(cg)
					sumB += uint64(cb)
					sumA += uint64(ca)
					count++
				}
			}
			// Viva gfx.Bitmap expects premultiplied BGRA (8 bits/channel).
			off := (y*targetSize + x) * 4
			pix[off+0] = byte((sumB / count) >> 8)
			pix[off+1] = byte((sumG / count) >> 8)
			pix[off+2] = byte((sumR / count) >> 8)
			pix[off+3] = byte((sumA / count) >> 8)
		}
	}

	return gfx.Bitmap{
		Pix:    pix,
		Width:  targetSize,
		Height: targetSize,
		Stride: targetSize * 4,
		ID:     1<<60 | 1,
	}
})

// BrandBitmap returns the 128x128 premultiplied BGRA heron mark for in-app chrome.
func BrandBitmap() gfx.Bitmap {
	return brandBitmapOnce()
}
