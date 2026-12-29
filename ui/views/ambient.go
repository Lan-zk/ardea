package views

import (
	"github.com/vivaui/viva/gfx"
	v "github.com/vivaui/viva/ui"
)

// DrawAmbient paints the two soft moving-with-the-book color orbs behind the
// workspace. Viva's page API has no live backdrop blur, so the frosted-glass
// surfaces sit over these low-alpha gradients plus token translucent fills.
func DrawAmbient(d *v.DrawContext, tok Tokens) {
	if d == nil {
		return
	}
	r := d.Rect
	if r.Width <= 0 || r.Height <= 0 {
		return
	}
	opacity := tok.AmbientOpacity
	if opacity <= 0 {
		opacity = 0.18
		if tok.Dark {
			opacity = 0.22
		}
	}
	orb := func(cx, cy, radius float32, color gfx.Color, angle float32) {
		if radius <= 0 {
			return
		}
		bounds := gfx.Rect{X: cx - radius, Y: cy - radius, Width: radius * 2, Height: radius * 2}
		d.Canvas.FillGradient(bounds, radius, angle, []gfx.GradientStop{
			gfx.Stop(0, color.WithAlpha(opacity)),
			gfx.Stop(0.42, color.WithAlpha(opacity*0.42)),
			gfx.Stop(1, color.WithAlpha(0)),
		})
	}
	w, h := r.Width, r.Height
	radius := w
	if h > radius {
		radius = h
	}
	orb(r.X+w*0.10, r.Y+h*0.07, radius*0.58, tok.AmbientC1, 135)
	orb(r.X+w*0.93, r.Y+h*0.94, radius*0.52, tok.AmbientC2, 315)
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
