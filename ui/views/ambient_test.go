package views

import (
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	v "github.com/vivaui/viva/ui"
)

func TestAmbientStateZeroIdleAndReduceMotion(t *testing.T) {
	tok := LightTokens("comfortable", 14)
	var now time.Duration
	cv := &gfx.Canvas{}
	cv.SetClock(func() time.Duration { return now })

	var st AmbientState
	st.SetTarget(tok.AmbientC1, tok.AmbientC2)
	if st.IsAnimating() {
		t.Fatal("initial SetTarget should settle immediately")
	}

	// Shift to a clearly distinct color to trigger the 900ms transition.
	st.SetTarget(tok.Amber, tok.Green)
	if !st.IsAnimating() {
		t.Fatal("distinct target should start transition")
	}

	dc := &v.DrawContext{
		Canvas: cv,
		Rect:   gfx.Rect{X: 0, Y: 0, Width: 1080, Height: 680},
	}

	// Start frame (t = 0s): animating and requests next frame.
	cv.BeginFrame()
	DrawAmbientState(dc, &st, tok)
	cv.EndFrame()
	if !st.IsAnimating() {
		t.Fatal("ambient should still be animating at t=0")
	}
	if _, ok := cv.NextFrame(); !ok {
		t.Fatal("ambient should request another frame while transitioning")
	}

	// Midpoint (t = 450ms): still animating.
	now = 450 * time.Millisecond
	cv.BeginFrame()
	DrawAmbientState(dc, &st, tok)
	cv.EndFrame()
	if !st.IsAnimating() {
		t.Fatal("ambient should still be animating at t=450ms")
	}

	// Past 900ms (t = 950ms): settled, stops requesting frames.
	now = 950 * time.Millisecond
	cv.BeginFrame()
	DrawAmbientState(dc, &st, tok)
	cv.EndFrame()
	if st.IsAnimating() {
		t.Fatal("ambient should settle after 900ms")
	}
	if _, ok := cv.NextFrame(); ok {
		t.Fatal("settled ambient must not request idle frames")
	}

	// ReduceMotion settles immediately on the next paint.
	cv.SetReduceMotion(true)
	st.SetTarget(tok.Accent, tok.Red)
	if !st.IsAnimating() {
		t.Fatal("new target sets animating before draw check")
	}
	now = 1000 * time.Millisecond
	cv.BeginFrame()
	DrawAmbientState(dc, &st, tok)
	cv.EndFrame()
	if st.IsAnimating() {
		t.Fatal("ReduceMotion should settle ambient immediately")
	}
	if _, ok := cv.NextFrame(); ok {
		t.Fatal("ReduceMotion ambient must not request frames")
	}
}

func TestVerifyLightSweepZeroIdleAndReduceMotion(t *testing.T) {
	tok := LightTokens("comfortable", 14)
	var now time.Duration
	cv := &gfx.Canvas{}
	cv.SetClock(func() time.Duration { return now })

	var st OutputsViewState
	st.TriggerVerifySweep()
	if !st.IsSweepAnimating() {
		t.Fatal("TriggerVerifySweep should mark sweep active")
	}

	dc := &v.DrawContext{
		Canvas: cv,
		Rect:   gfx.Rect{X: 0, Y: 0, Width: 760, Height: 600},
	}

	cv.BeginFrame()
	drawVerifyLightSweep(tok, dc, &st)
	cv.EndFrame()
	if !st.IsSweepAnimating() {
		t.Fatal("sweep should be active at t=0")
	}
	if _, ok := cv.NextFrame(); !ok {
		t.Fatal("sweep should request frame while running")
	}

	now = 950 * time.Millisecond
	cv.BeginFrame()
	drawVerifyLightSweep(tok, dc, &st)
	cv.EndFrame()
	if st.IsSweepAnimating() {
		t.Fatal("sweep should stop after 900ms")
	}
	if _, ok := cv.NextFrame(); ok {
		t.Fatal("completed sweep must not request idle frames")
	}

	cv.SetReduceMotion(true)
	st.TriggerVerifySweep()
	now = 1000 * time.Millisecond
	cv.BeginFrame()
	drawVerifyLightSweep(tok, dc, &st)
	cv.EndFrame()
	if st.IsSweepAnimating() {
		t.Fatal("ReduceMotion should disable sweep immediately")
	}
	if _, ok := cv.NextFrame(); ok {
		t.Fatal("ReduceMotion sweep must not request frames")
	}
}
