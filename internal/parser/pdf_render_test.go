package parser

import (
	"bytes"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func TestRenderPDFPagePNG(t *testing.T) {
	path := filepath.Join(t.TempDir(), "one.pdf")
	if err := os.WriteFile(path, DoctorPDF(false), 0600); err != nil {
		t.Fatal(err)
	}
	b, w, h, err := RenderPDFPagePNG(t.Context(), path, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(b))
	if err != nil || !bytes.HasPrefix(b, []byte("\x89PNG")) || w <= 0 || h <= 0 || cfg.Width != w || cfg.Height != h {
		t.Fatalf("%dx%d %v %v", w, h, cfg, err)
	}
	for _, n := range []int{0, 2} {
		if _, _, _, err := RenderPDFPagePNG(t.Context(), path, n, 150); err == nil {
			t.Errorf("accepted page %d", n)
		}
	}
}
