package parser

import (
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Lan-zk/ardea/internal/model"
)

const (
	lowPageChars    = 40
	highDuplication = .35
	highGarbled     = .05
	// Bound expansion of untrusted sparse page numbers into a low-page list.
	maxDiagnosticPages = 1_000_000
)

type QualityMetrics struct {
	PageCount, TextPages, CharCount                int
	LowTextPages                                   []int
	DuplicateRatio, GarbledRatio, FootnoteCoverage float64
	pageText                                       map[int]int
}

// MeasureQuality counts text from the body only. Page hints can identify blank
// pages but cannot add characters or turn an empty page into a text page.
func MeasureQuality(d *model.CanonicalDocument, diag *ExtractedDiagnostics) QualityMetrics {
	m := QualityMetrics{pageText: map[int]int{}}
	low := map[int]bool{}
	if diag != nil {
		m.PageCount = diag.PageCount
		for _, p := range diag.LowTextPages {
			low[p] = true
			m.PageCount = max(m.PageCount, p)
		}
	}
	seen := map[string]bool{}
	total, bad, dup := 0, 0, 0
	for _, b := range d.Blocks {
		n := utf8.RuneCountInString(b.RawText)
		m.CharCount += n
		for _, line := range strings.Split(b.RawText, "\n") {
			text := []rune(strings.Join(strings.Fields(line), ""))
			total += len(text)
			for _, r := range text {
				if r == utf8.RuneError || unicode.IsControl(r) || unicode.Is(unicode.Co, r) {
					bad++
				}
			}
			// Count repeated runs inside a single OCR block as well as repeated lines.
			for len(text) > 0 {
				size := min(16, len(text))
				key := string(text[:size])
				if seen[key] {
					dup += size
				}
				seen[key] = true
				text = text[size:]
			}
		}
		pages := map[int]bool{}
		for _, l := range b.Locations {
			pages[l.PageIndex] = true
			m.PageCount = max(m.PageCount, l.PageIndex)
		}
		for _, l := range b.Locations {
			if r := l.TextRange; r != nil && r[0] >= 0 && r[0] < r[1] && r[1] <= len(b.RawText) {
				m.pageText[l.PageIndex] += utf8.RuneCountInString(b.RawText[r[0]:r[1]])
			} else if pages[l.PageIndex] {
				m.pageText[l.PageIndex] += n / len(pages)
				pages[l.PageIndex] = false
			}
		}
	}
	m.DuplicateRatio = float64(dup) / float64(max(total, 1))
	m.GarbledRatio = float64(bad) / float64(max(total, 1))
	for p := 1; p <= min(m.PageCount, maxDiagnosticPages); p++ {
		if m.pageText[p] > 0 {
			m.TextPages++
		}
		if low[p] || m.pageText[p] < lowPageChars {
			m.LowTextPages = append(m.LowTextPages, p)
		}
	}
	linked := 0
	for _, n := range d.Footnotes {
		if n.RefByBlockID != "" {
			linked++
		}
	}
	if len(d.Footnotes) > 0 {
		m.FootnoteCoverage = float64(linked) / float64(len(d.Footnotes))
	}
	return m
}

func EvaluateDocumentQuality(d *model.CanonicalDocument, diag *ExtractedDiagnostics) (*model.ParseQuality, []string) {
	m := MeasureQuality(d, diag)
	var flags []string
	if m.CharCount == 0 || (m.PageCount > 0 && 5*len(m.LowTextPages) >= m.PageCount) {
		flags = append(flags, "low_text")
	}
	if m.DuplicateRatio >= highDuplication {
		flags = append(flags, "high_duplication")
	}
	if m.GarbledRatio >= highGarbled {
		flags = append(flags, "high_garbled")
	}
	q := &model.ParseQuality{
		TextChars:        m.CharCount,
		BlockCount:       len(d.Blocks),
		PageCount:        m.PageCount,
		TextPages:        m.TextPages,
		LowTextPages:     slices.Clone(m.LowTextPages),
		DuplicateRatio:   m.DuplicateRatio,
		GarbledRatio:     m.GarbledRatio,
		FootnoteCoverage: m.FootnoteCoverage,
		Warnings:         slices.Clone(d.Warnings),
	}
	q.Score = max(0, 1-m.DuplicateRatio-m.GarbledRatio)
	if m.PageCount > 0 {
		q.Score *= 1 - float64(len(m.LowTextPages))/float64(m.PageCount)
	}
	if m.CharCount == 0 {
		q.Score = 0
	}
	q.Grade = "ok"
	if len(flags) > 0 {
		q.Grade = "review"
	}
	return q, flags
}

func ShouldAdoptUpgrade(base, candidate *model.CanonicalDocument) (bool, string) {
	if base == nil || candidate == nil || len(candidate.Blocks) == 0 || len(candidate.Sections) == 0 || candidate.Book.BookID != base.Book.BookID {
		return false, "incomplete or unrelated OCR document"
	}
	if err := validateDocument(candidate, ParseOptions{BookID: base.Book.BookID}); err != nil {
		return false, err.Error()
	}
	a, c := MeasureQuality(base, nil), MeasureQuality(candidate, nil)
	if c.DuplicateRatio >= highDuplication || slices.Contains(candidate.QualityFlags, "high_duplication") {
		return false, "high_duplication"
	}
	if c.GarbledRatio >= highGarbled || slices.Contains(candidate.QualityFlags, "high_garbled") {
		return false, "high_garbled"
	}
	if c.DuplicateRatio > a.DuplicateRatio+.05 || c.GarbledRatio > a.GarbledRatio+.005 {
		return false, "increased duplication or garbling"
	}
	if c.FootnoteCoverage < a.FootnoteCoverage {
		return false, "lost footnote coverage"
	}
	oldPages, newPages := pageContent(base), pageContent(candidate)
	improved := false
	for p, n := range a.pageText {
		if n >= lowPageChars && (c.pageText[p] < lowPageChars || c.pageText[p]*10 < n*9 || !preservesPage(oldPages[p], newPages[p])) {
			return false, fmt.Sprintf("lost text on page %d", p)
		}
	}
	for p, n := range c.pageText {
		if n >= lowPageChars && a.pageText[p] < lowPageChars {
			improved = true
		}
	}
	effective := func(m QualityMetrics) float64 { return float64(m.CharCount) * (1 - m.GarbledRatio - m.DuplicateRatio) }
	if effective(c) < effective(a) || (!improved && effective(c) <= effective(a)*1.05) {
		return false, "no material improvement in effective text coverage"
	}
	return true, "improved text coverage"
}

// Compare text independently of paragraph breaks. Without byte ranges a
// multi-page block can only be checked as a whole on its listed pages.
func pageContent(d *model.CanonicalDocument) map[int]string {
	parts := map[int][]string{}
	for _, b := range d.Blocks {
		for _, loc := range b.Locations {
			text := b.RawText
			if span := loc.TextRange; span != nil && span[0] >= 0 && span[0] < span[1] && span[1] <= len(text) {
				text = text[span[0]:span[1]]
			}
			parts[loc.PageIndex] = append(parts[loc.PageIndex], text)
		}
	}
	out := map[int]string{}
	for p, blocks := range parts {
		out[p] = strings.ToLower(strings.Join(strings.Fields(strings.Join(blocks, "")), ""))
	}
	return out
}

// Sample up to 32 short passages per page to catch replacement by unrelated
// text of similar length while tolerating small OCR and layout differences.
// Matches must also follow reading order so reversed or interleaved columns fail
// even when every passage still appears on the page.
func preservesPage(old, new string) bool {
	if strings.Contains(new, old) {
		return true
	}
	text := []rune(old)
	hits, samples := 0, 0
	var positions []int
	cursor := 0
	for i := 0; i+8 <= len(text); i += max(8, (len(text)+31)/32) {
		samples++
		frag := string(text[i : i+8])
		pos := -1
		if j := strings.Index(new[cursor:], frag); j >= 0 {
			pos = cursor + j
		} else if j := strings.Index(new, frag); j >= 0 {
			pos = j
		}
		if pos < 0 {
			continue
		}
		hits++
		positions = append(positions, pos)
		cursor = pos + len(frag)
	}
	if samples == 0 || hits*2 < samples {
		return false
	}
	lis := longestIncreasingSubsequence(positions)
	return lis*10 >= hits*7 && lis*2 >= samples
}

func longestIncreasingSubsequence(seq []int) int {
	best := 0
	dp := make([]int, len(seq))
	for i, v := range seq {
		dp[i] = 1
		for j := 0; j < i; j++ {
			if seq[j] < v && dp[j]+1 > dp[i] {
				dp[i] = dp[j] + 1
			}
		}
		best = max(best, dp[i])
	}
	return best
}
