// Package fonts embeds permissive open-source typefaces inspired by the
// Obsidian Waitforit theme (ET Book MIT + Newsreader SIL OFL + Noto Serif SC SIL OFL).
//
// IMPORTANT: Only desktop UI packages (ui/views) should import this package so
// the pure-Go CLI binary (cmd/ardea) stays lean.
package fonts

import _ "embed"

//go:embed et-book-roman-line-figures.ttf
var ETBookRoman []byte

//go:embed et-book-bold-line-figures.ttf
var ETBookBold []byte

//go:embed et-book-display-italic-old-style-figures.ttf
var ETBookItalic []byte

//go:embed newsreader-400.ttf
var NewsreaderRegular []byte

//go:embed noto-serif-sc-400.ttf
var NotoSerifSCRegular []byte
