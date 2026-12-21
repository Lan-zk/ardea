package views

import (
	"strings"
	"sync"

	"github.com/Lan-zk/ardea/assets/fonts"
	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

// FontOption represents a selectable font preset or system font family.
type FontOption struct {
	Key   string
	Label string
}

var (
	embedOnce         sync.Once
	etBookFamily      string
	newsreaderFamily  string
	notoSerifSCFamily string

	sysFontsOnce    sync.Once
	sysFontFamilies []string

	sysMonoOnce     sync.Once
	sysMonoFamilies []string
)

// InitEmbeddedFonts registers Ardea's bundled Waitforit-inspired TTF fonts once per process.
// In headless/unsupported environments (e.g. unit tests), registration errors are safely ignored.
func InitEmbeddedFonts() {
	embedOnce.Do(func() {
		register := func(data []byte) string {
			if len(data) == 0 {
				return ""
			}
			fam, _, err := app.RegisterFont(data)
			if err != nil {
				return ""
			}
			return fam
		}
		if fam := register(fonts.ETBookRoman); fam != "" {
			etBookFamily = fam
		}
		_ = register(fonts.ETBookBold)
		_ = register(fonts.ETBookItalic)
		if fam := register(fonts.NewsreaderRegular); fam != "" {
			newsreaderFamily = fam
		}
		if fam := register(fonts.NotoSerifSCRegular); fam != "" {
			notoSerifSCFamily = fam
		}
	})
}

// EmbeddedFontFamilies returns the registered family names for the bundled fonts.
func EmbeddedFontFamilies() (etBook, newsreader, notoSerifSC string) {
	InitEmbeddedFonts()
	return etBookFamily, newsreaderFamily, notoSerifSCFamily
}

// InstalledFonts returns a cached, filtered list of system proportional font families
// suitable for reading prose or UI text.
func InstalledFonts() []string {
	sysFontsOnce.Do(func() {
		raw := app.FontFamilies()
		out := make([]string, 0, len(raw))
		for _, f := range raw {
			if isProseFriendlyFamily(f) {
				out = append(out, f)
			}
		}
		sysFontFamilies = out
	})
	return sysFontFamilies
}

// InstalledMonoFonts returns a cached list of system fixed-pitch font families.
func InstalledMonoFonts() []string {
	sysMonoOnce.Do(func() {
		raw := app.MonospaceFamilies()
		out := make([]string, 0, len(raw))
		for _, f := range raw {
			if strings.TrimSpace(f) != "" && !strings.HasPrefix(f, ".") {
				out = append(out, f)
			}
		}
		sysMonoFamilies = out
	})
	return sysMonoFamilies
}

func isProseFriendlyFamily(name string) bool {
	n := strings.TrimSpace(name)
	if n == "" || strings.HasPrefix(n, ".") || strings.HasPrefix(n, "@") {
		return false
	}
	lower := strings.ToLower(n)
	for _, skip := range []string{
		"symbol", "dingbat", "emoji", "webdings", "wingdings",
		"lastresort", "braille", "ornament", "math",
	} {
		if strings.Contains(lower, skip) {
			return false
		}
	}
	return true
}

var preferredSystemUIFamilies = []string{
	"PingFang SC",
	"SF Pro",
	"SF Pro Text",
	"Inter",
	"Sarasa UI SC",
	"LXGW WenKai",
	"LXGW WenKai Screen",
	"Microsoft YaHei",
	"Segoe UI",
	"Helvetica Neue",
	"Noto Sans SC",
}

// ReadingFontOptions returns available reading/Wiki font presets plus curated system fonts.
func ReadingFontOptions() []FontOption {
	InitEmbeddedFonts()
	opts := []FontOption{
		{Key: "waitforit", Label: "经典书卷衬线 · ET Book + 思源宋体"},
		{Key: "newsreader", Label: "现代编辑衬线 · Newsreader + 思源宋体"},
		{Key: "noto-serif", Label: "思源宋体 · Noto Serif SC"},
		{Key: "system", Label: "跟随界面无衬线"},
	}
	installed := InstalledFonts()
	instSet := make(map[string]bool, len(installed))
	for _, f := range installed {
		instSet[f] = true
	}
	added := map[string]bool{}
	for _, pref := range preferredSystemUIFamilies {
		if instSet[pref] && !added[pref] {
			opts = append(opts, FontOption{Key: pref, Label: "系统 · " + pref})
			added[pref] = true
		}
	}
	return opts
}

// UIFontOptions returns available interface font choices.
func UIFontOptions() []FontOption {
	InitEmbeddedFonts()
	opts := []FontOption{
		{Key: "", Label: "系统默认无衬线"},
		{Key: "noto-serif", Label: "思源宋体 (内嵌)"},
		{Key: "et-book", Label: "ET Book (内嵌)"},
		{Key: "newsreader", Label: "Newsreader (内嵌)"},
	}
	installed := InstalledFonts()
	instSet := make(map[string]bool, len(installed))
	for _, f := range installed {
		instSet[f] = true
	}
	for _, pref := range preferredSystemUIFamilies {
		if instSet[pref] {
			opts = append(opts, FontOption{Key: pref, Label: "系统 · " + pref})
		}
	}
	return opts
}

// MonoFontOptions returns available monospace font choices.
func MonoFontOptions() []FontOption {
	opts := []FontOption{
		{Key: "", Label: "系统等宽 (System)"},
		{Key: "classic", Label: "经典等宽 (Classic)"},
	}
	for i, f := range InstalledMonoFonts() {
		if i >= 16 {
			break
		}
		opts = append(opts, FontOption{Key: f, Label: f})
	}
	return opts
}

// ResolveReadingFace maps a reading font key to a gfx.FontFace with CJK fallback.
func ResolveReadingFace(choice string) gfx.FontFace {
	InitEmbeddedFonts()
	et := etBookFamily
	if et == "" {
		et = "ETBookOTF"
	}
	nr := newsreaderFamily
	if nr == "" {
		nr = "Newsreader"
	}
	noto := notoSerifSCFamily
	if noto == "" {
		noto = "Noto Serif SC"
	}

	switch strings.TrimSpace(choice) {
	case "", "waitforit":
		return gfx.FontStack(gfx.FontFamily(et), noto, "PingFang SC")
	case "newsreader":
		return gfx.FontStack(gfx.FontFamily(nr), noto, "PingFang SC")
	case "noto-serif":
		return gfx.FontStack(gfx.FontFamily(noto), "PingFang SC")
	case "system":
		return 0
	default:
		return gfx.FontStack(gfx.FontFamily(choice), noto, "PingFang SC")
	}
}

// ResolveMonoFace maps a monospace font key to a gfx.MonoFace.
func ResolveMonoFace(choice string) gfx.MonoFace {
	switch strings.TrimSpace(choice) {
	case "":
		return gfx.MonoSystem
	case "classic":
		return gfx.MonoClassic
	default:
		return gfx.MonoFamily(choice)
	}
}

// ApplyInterfaceFont sets the process-wide Viva proportional interface font family.
func ApplyInterfaceFont(choice string) bool {
	InitEmbeddedFonts()
	var fam string
	switch strings.TrimSpace(choice) {
	case "":
		fam = ""
	case "noto-serif":
		fam = notoSerifSCFamily
		if fam == "" {
			fam = "Noto Serif SC"
		}
	case "et-book":
		fam = etBookFamily
		if fam == "" {
			fam = "ETBookOTF"
		}
	case "newsreader":
		fam = newsreaderFamily
		if fam == "" {
			fam = "Newsreader"
		}
	default:
		fam = strings.TrimSpace(choice)
	}
	return app.SetInterfaceFontFamily(fam)
}
