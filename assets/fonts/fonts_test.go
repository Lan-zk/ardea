package fonts_test

import (
	"testing"

	"github.com/Lan-zk/ardea/assets/fonts"
)

func TestBundledFontsEmbedded(t *testing.T) {
	cases := []struct {
		name string
		data []byte
	}{
		{"ETBookRoman", fonts.ETBookRoman},
		{"ETBookBold", fonts.ETBookBold},
		{"ETBookItalic", fonts.ETBookItalic},
		{"NewsreaderRegular", fonts.NewsreaderRegular},
		{"NotoSerifSCRegular", fonts.NotoSerifSCRegular},
	}
	for _, tc := range cases {
		if len(tc.data) < 1024 {
			t.Fatalf("%s embedded font too small: %d bytes", tc.name, len(tc.data))
		}
		// TrueType / OpenType sfnt signature: 0x00010000 or "OTTO"
		sig := string(tc.data[:4])
		if sig != "\x00\x01\x00\x00" && sig != "OTTO" {
			t.Fatalf("%s unexpected sfnt header %x", tc.name, tc.data[:4])
		}
	}
}
