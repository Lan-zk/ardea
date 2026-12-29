package views

import (
	"math"
	"sync"

	"github.com/vivaui/viva/gfx"
	v "github.com/vivaui/viva/ui"
)

const (
	ambientSpriteSize   = 96
	ambientBlurSigma    = 11.0
	ambientTransitionS  = 0.9
	ambientQuantizeStep = 2 // RGB byte tolerance to skip redundant bitmap uploads
)

var (
	ambientAlphaOnce sync.Once
	ambientAlphaMask []byte
)

// getAmbientAlphaMask generates a 96x96 premultiplied white Gaussian-blurred
// circular alpha mask once per process so colorizing an ambient orb only
// multiplies bytes without re-running Gaussian blur.
func getAmbientAlphaMask() []byte {
	ambientAlphaOnce.Do(func() {
		const size = ambientSpriteSize
		src := make([]byte, size*size*4)
		cx := float64(size-1) * 0.5
		cy := float64(size-1) * 0.5
		discR := float64(size) * 0.28
		for y := 0; y < size; y++ {
			for x := 0; x < size; x++ {
				dx := float64(x) - cx
				dy := float64(y) - cy
				d := math.Hypot(dx, dy)
				if d <= discR {
					off := (y*size + x) * 4
					src[off+0] = 255
					src[off+1] = 255
					src[off+2] = 255
					src[off+3] = 255
				}
			}
		}
		blurred := gfx.GaussianBlurBitmap(gfx.Bitmap{
			Pix:    src,
			Width:  size,
			Height: size,
			Stride: size * 4,
		}, ambientBlurSigma)
		mask := make([]byte, size*size)
		if BitmapValid(blurred) {
			for i := 0; i < size*size; i++ {
				mask[i] = blurred.Pix[i*4+3]
			}
		}
		ambientAlphaMask = mask
	})
	return ambientAlphaMask
}

// buildOrbBitmap returns a tightly packed premultiplied BGRA sprite tinted to col at alpha opacity.
func buildOrbBitmap(id uint64, ver uint32, col gfx.Color, opacity float32) gfx.Bitmap {
	const size = ambientSpriteSize
	mask := getAmbientAlphaMask()
	pix := make([]byte, size*size*4)
	if opacity < 0 {
		opacity = 0
	} else if opacity > 1 {
		opacity = 1
	}
	fr := float32(col.Red)
	fg := float32(col.Green)
	fb := float32(col.Blue)
	for i := 0; i < size*size; i++ {
		ma := float32(mask[i]) / 255.0
		a := ma * opacity
		if a <= 0 {
			continue
		}
		off := i * 4
		pix[off+0] = byte(clamp01(fb*a)*255 + 0.5)
		pix[off+1] = byte(clamp01(fg*a)*255 + 0.5)
		pix[off+2] = byte(clamp01(fr*a)*255 + 0.5)
		pix[off+3] = byte(clamp01(a)*255 + 0.5)
	}
	return gfx.Bitmap{
		Pix:     pix,
		Width:   size,
		Height:  size,
		Stride:  size * 4,
		ID:      id,
		Version: ver,
	}
}

func clamp01(x float32) float32 {
	if x < 0 {
		return 0
	}
	if x > 1 {
		return 1
	}
	return x
}

func colorDiffMaxByte(a, b gfx.Color) int {
	dr := int(math.Abs(float64(a.Red-b.Red)) * 255)
	dg := int(math.Abs(float64(a.Green-b.Green)) * 255)
	db := int(math.Abs(float64(a.Blue-b.Blue)) * 255)
	m := dr
	if dg > m {
		m = dg
	}
	if db > m {
		m = db
	}
	return m
}

// AmbientState caches the two Gaussian-blurred ambient orb bitmaps and drives
// smooth 900ms color transitions when the active book cover changes. When
// settled, drawing performs zero allocations and requests no animation frames.
type AmbientState struct {
	initialized bool
	animating   bool
	startSec    float64
	hasStart    bool

	fromC1, fromC2 gfx.Color
	curC1, curC2   gfx.Color
	toC1, toC2     gfx.Color

	id1, id2   uint64
	ver1, ver2 uint32
	orb1, orb2 gfx.Bitmap
	cachedC1   gfx.Color
	cachedC2   gfx.Color
	cachedOp   float32
}

// SetTarget updates the desired ambient orb colors. If they differ from the
// current target, a 900ms smooth transition starts on the next paint clock tick.
func (st *AmbientState) SetTarget(c1, c2 gfx.Color) {
	if st == nil {
		return
	}
	if !st.initialized {
		st.initialized = true
		st.fromC1, st.curC1, st.toC1 = c1, c1, c1
		st.fromC2, st.curC2, st.toC2 = c2, c2, c2
		st.animating = false
		return
	}
	if colorDiffMaxByte(st.toC1, c1) <= ambientQuantizeStep && colorDiffMaxByte(st.toC2, c2) <= ambientQuantizeStep {
		return
	}
	st.fromC1, st.fromC2 = st.curC1, st.curC2
	st.toC1, st.toC2 = c1, c2
	st.animating = true
	st.hasStart = false
}

// IsAnimating reports whether an ambient color transition is currently running.
func (st *AmbientState) IsAnimating() bool {
	return st != nil && st.animating
}

func (st *AmbientState) ensureIDs() {
	if st.id1 == 0 {
		st.id1 = 1<<60 | (pageBitmapSeq.Add(1) + 1024)
	}
	if st.id2 == 0 {
		st.id2 = 1<<60 | (pageBitmapSeq.Add(1) + 1024)
	}
}

// DrawAmbientState paints the two softly blurred Vibrancy orbs behind the workspace.
func DrawAmbientState(d *v.DrawContext, st *AmbientState, tok Tokens) {
	if d == nil || d.Rect.Width <= 0 || d.Rect.Height <= 0 {
		return
	}
	if st == nil {
		DrawAmbient(d, tok)
		return
	}
	opacity := tok.AmbientOpacity
	if opacity <= 0 {
		opacity = 0.18
		if tok.Dark {
			opacity = 0.22
		}
	}
	if !st.initialized {
		st.SetTarget(tok.AmbientC1, tok.AmbientC2)
	}

	if st.animating {
		if d.Canvas.ReduceMotion() {
			st.curC1, st.curC2 = st.toC1, st.toC2
			st.animating = false
		} else {
			now := d.Canvas.Now().Seconds()
			if !st.hasStart || st.startSec > now {
				st.startSec = now
				st.hasStart = true
			}
			elapsed := now - st.startSec
			if elapsed >= ambientTransitionS {
				st.curC1, st.curC2 = st.toC1, st.toC2
				st.animating = false
			} else {
				p := float32(elapsed / ambientTransitionS)
				eased := EaseCurveEmphasized(p)
				st.curC1 = blendColor(st.fromC1, st.toC1, eased)
				st.curC2 = blendColor(st.fromC2, st.toC2, eased)
				d.Canvas.RequestFrame()
			}
		}
	}

	st.ensureIDs()
	opChanged := math.Abs(float64(st.cachedOp-opacity)) > 0.005
	if !BitmapValid(st.orb1) || opChanged || colorDiffMaxByte(st.cachedC1, st.curC1) > ambientQuantizeStep {
		st.ver1++
		st.orb1 = buildOrbBitmap(st.id1, st.ver1, st.curC1, opacity)
		st.cachedC1 = st.curC1
	}
	if !BitmapValid(st.orb2) || opChanged || colorDiffMaxByte(st.cachedC2, st.curC2) > ambientQuantizeStep {
		st.ver2++
		st.orb2 = buildOrbBitmap(st.id2, st.ver2, st.curC2, opacity)
		st.cachedC2 = st.curC2
	}
	if opChanged {
		st.cachedOp = opacity
	}

	r := d.Rect
	w, h := r.Width, r.Height
	// Match Apple Books Vibrancy sizing: ~42vw top-left and ~36vw bottom-right.
	s1 := w * 0.62
	if s1 < 420 {
		s1 = 420
	}
	s2 := w * 0.54
	if s2 < 360 {
		s2 = 360
	}
	d.Canvas.DrawBitmap(st.orb1, gfx.Rect{
		X:      r.X - s1*0.30,
		Y:      r.Y - s1*0.34,
		Width:  s1,
		Height: s1,
	})
	d.Canvas.DrawBitmap(st.orb2, gfx.Rect{
		X:      r.X + w - s2*0.72,
		Y:      r.Y + h - s2*0.64,
		Width:  s2,
		Height: s2,
	})
}

// DrawAmbient paints static Gaussian-blurred ambient orbs when no AmbientState is held.
func DrawAmbient(d *v.DrawContext, tok Tokens) {
	if d == nil || d.Rect.Width <= 0 || d.Rect.Height <= 0 {
		return
	}
	var tmp AmbientState
	tmp.SetTarget(tok.AmbientC1, tok.AmbientC2)
	DrawAmbientState(d, &tmp, tok)
}

// blendColor mixes a toward b by t (0 keeps a, 1 returns b).
func blendColor(a, b gfx.Color, t float32) gfx.Color {
	if t < 0 {
		t = 0
	}
	if t > 1 {
		t = 1
	}
	return gfx.Color{
		Red:   a.Red + (b.Red-a.Red)*t,
		Green: a.Green + (b.Green-a.Green)*t,
		Blue:  a.Blue + (b.Blue-a.Blue)*t,
		Alpha: a.Alpha + (b.Alpha-a.Alpha)*t,
	}
}
