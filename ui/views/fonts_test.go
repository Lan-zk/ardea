package views

import "testing"

func TestFontFilteringAndResolution(t *testing.T) {
	InitEmbeddedFonts()

	if isProseFriendlyFamily(".SF NS") {
		t.Fatalf("hidden dot family should be filtered")
	}
	if isProseFriendlyFamily("Apple Symbols") || isProseFriendlyFamily("Wingdings") {
		t.Fatalf("symbol/wingdings family should be filtered")
	}
	if !isProseFriendlyFamily("PingFang SC") {
		t.Fatalf("PingFang SC should be allowed")
	}

	if face := ResolveReadingFace("waitforit"); face == 0 {
		t.Fatalf("expected non-zero FontFace for waitforit stack")
	}
	if face := ResolveReadingFace("newsreader"); face == 0 {
		t.Fatalf("expected non-zero FontFace for newsreader stack")
	}
	if face := ResolveReadingFace("system"); face != 0 {
		t.Fatalf("expected 0 FontFace for system preset, got %v", face)
	}
	if mono := ResolveMonoFace("classic"); mono == 0 {
		t.Fatalf("expected non-zero MonoClassic for classic preset")
	}
}
