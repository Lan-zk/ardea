package anchor

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Lan-zk/ardea/internal/model"
)

var (
	definition         = regexp.MustCompile(`(?m)^\[\^a_[\w-]+\]:[^\n]*(?:\n    [^\n]*)*(?:\n|$)`)
	numberedDefinition = regexp.MustCompile(`(?m)^\[\^\d+\]:[^\n]*(?:\n    [^\n]*)*(?:\n|$)`)
	numberedRef        = regexp.MustCompile(`\[\^(\d+)\]`)
	citation           = regexp.MustCompile(`\{\{quote:(a_[\w-]+)\}\}|\[\^(a_[\w-]+)\]`)
	malformedCite      = regexp.MustCompile(`\[\^(a_[0-9a-f]{4,32})[^0-9a-f\]][^\]]*\]`)
	bareAnchorID       = regexp.MustCompile(`\ba_[0-9a-f]{6,32}\b`)
	backtickFootnote   = regexp.MustCompile("`(" + `\[\^(?:a_[0-9a-f]{4,32}|\d+)\]` + ")`")
	emptyParens        = regexp.MustCompile(`[（(]\s*[)）]`)
)

var outerQuotes = map[rune]string{
	'“': "”",
	'"': `"`,
	'「': "」",
	'『': "』",
}

func consumeOptionalSameRef(s, id string) int {
	trimmed := strings.TrimLeft(s, " \t")
	ws := len(s) - len(trimmed)
	ref := "[^" + id + "]"
	if strings.HasPrefix(trimmed, ref) {
		return ws + len(ref)
	}
	return 0
}

// FormatBookTitle wraps title in Chinese book title marks unless already present.
func FormatBookTitle(title string) string {
	if strings.Contains(title, "《") && strings.Contains(title, "》") {
		return title
	}
	return "《" + title + "》"
}

// ExpandNumberedCitations strips machine-owned numbered footnote definitions and restores [^n]
// references back to [^a_...] anchor IDs using the frontmatter anchors map, leaving human-authored
// numbered footnotes untouched.
func ExpandNumberedCitations(md string, anchors map[string]string) string {
	norm := strings.ReplaceAll(md, "\r\n", "\n")
	if len(anchors) == 0 {
		return norm
	}
	body := numberedDefinition.ReplaceAllStringFunc(norm, func(def string) string {
		if m := numberedRef.FindStringSubmatch(def); len(m) > 1 && anchors[m[1]] != "" {
			return ""
		}
		return def
	})
	return numberedRef.ReplaceAllStringFunc(body, func(tok string) string {
		m := numberedRef.FindStringSubmatch(tok)
		if len(m) > 1 {
			if id := anchors[m[1]]; id != "" {
				return "[^" + id + "]"
			}
		}
		return tok
	})
}

func BackfillMarkdown(md string, lookup func(string) (*model.Anchor, *model.Book, error)) (string, []string, error) {
	filled, _, ids, err := backfill(md, false, lookup)
	return filled, ids, err
}

// BackfillNumberedMarkdown replaces {{quote:a_...}} and [^a_...] with clean sequential [^1]..[^N]
// citations and returns the frontmatter anchor mapping {"1": "a_..."}.
func BackfillNumberedMarkdown(md string, lookup func(string) (*model.Anchor, *model.Book, error)) (string, map[string]string, []string, error) {
	return backfill(md, true, lookup)
}

func backfill(md string, numbered bool, lookup func(string) (*model.Anchor, *model.Book, error)) (string, map[string]string, []string, error) {
	body := definition.ReplaceAllString(md, "")
	reservedNums := map[int]bool{}
	for _, m := range numberedDefinition.FindAllString(body, -1) {
		if rm := numberedRef.FindStringSubmatch(m); len(rm) > 1 {
			if n, err := strconv.Atoi(rm[1]); err == nil && n > 0 {
				reservedNums[n] = true
			}
		}
	}
	nextNum := 1
	body = sanitizeLeakedAnchors(body, numbered, lookup)
	quotes := map[string]string{}
	labelByID := map[string]string{}
	anchorMap := map[string]string{}
	var ids, defs []string
	var out strings.Builder
	last := 0
	previousQuote := ""
	for _, m := range citation.FindAllStringSubmatchIndex(body, -1) {
		if m[0] < last {
			continue
		}
		inline := m[2] >= 0
		group := 4
		if inline {
			group = 2
		}
		id := body[m[group]:m[group+1]]
		gap := body[last:m[0]]
		if !inline && previousQuote == id && strings.Trim(gap, " \t") == "" {
			last = m[1]
			previousQuote = ""
			continue
		}
		previousQuote = ""
		nextLast := m[1]
		if inline {
			if r, size := utf8.DecodeLastRuneInString(gap); size > 0 {
				if closeQ, ok := outerQuotes[r]; ok {
					rest := body[m[1]:]
					if strings.HasPrefix(rest, closeQ) {
						gap = gap[:len(gap)-size]
						nextLast += len(closeQ)
						nextLast += consumeOptionalSameRef(body[nextLast:], id)
					} else if n := consumeOptionalSameRef(rest, id); n > 0 && strings.HasPrefix(rest[n:], closeQ) {
						gap = gap[:len(gap)-size]
						nextLast += n + len(closeQ)
					}
				}
			}
		}
		if _, ok := quotes[id]; !ok {
			a, b, err := lookup(id)
			if err != nil {
				return "", nil, nil, err
			}
			if a == nil || b == nil {
				return "", nil, nil, fmt.Errorf("unknown citation %s", id)
			}
			quotes[id] = a.Exact
			ids = append(ids, id)
			label := id
			if numbered {
				for reservedNums[nextNum] {
					nextNum++
				}
				label = fmt.Sprintf("%d", nextNum)
				reservedNums[nextNum] = true
				nextNum++
				anchorMap[label] = id
			}
			labelByID[id] = label
			page := a.PageLabel
			if page != "" {
				page = "(" + page + ")"
			}
			defs = append(defs, fmt.Sprintf(`[^%s]: %s%s: "%s"`, label, FormatBookTitle(b.Title), page, strings.ReplaceAll(a.Exact, "\n", "\n    ")))
		}
		out.WriteString(gap)
		if inline {
			if nextLast == m[1] {
				previousQuote = id
			}
			if hasSingleOuterPair(quotes[id]) {
				out.WriteString(quotes[id])
			} else {
				fmt.Fprintf(&out, "“%s”", innerQuotesToSingle(quotes[id]))
			}
		}
		fmt.Fprintf(&out, "[^%s]", labelByID[id])
		last = nextLast
	}
	if len(ids) == 0 {
		return body, nil, nil, nil
	}
	out.WriteString(body[last:])
	return strings.TrimRight(out.String(), "\r\n") + "\n\n" + strings.Join(defs, "\n") + "\n", anchorMap, ids, nil
}

// NormalizeCitationTags unwraps backticked citations and normalizes malformed
// citation tags (e.g. [^a_1234abcd:extra]) to [^a_1234abcd] so downstream
// authorization and quarantine checks see every cited anchor ID.
func NormalizeCitationTags(md string) string {
	md = backtickFootnote.ReplaceAllString(md, "$1")
	return malformedCite.ReplaceAllString(md, "[^$1]")
}

func sanitizeLeakedAnchors(body string, cleanBare bool, lookup func(string) (*model.Anchor, *model.Book, error)) string {
	body = backtickFootnote.ReplaceAllString(body, "$1")
	body = malformedCite.ReplaceAllStringFunc(body, func(tok string) string {
		m := malformedCite.FindStringSubmatch(tok)
		if len(m) > 1 {
			if a, b, err := lookup(m[1]); err == nil && a != nil && b != nil {
				return "[^" + m[1] + "]"
			}
		}
		return ""
	})
	if !cleanBare {
		return body
	}
	// Protect valid {{quote:a_...}} and [^a_...] tokens while normalizing bare a_<hex> IDs.
	var out strings.Builder
	last := 0
	for _, m := range citation.FindAllStringIndex(body, -1) {
		out.WriteString(replaceBareAnchorIDs(body[last:m[0]], lookup))
		out.WriteString(body[m[0]:m[1]])
		last = m[1]
	}
	out.WriteString(replaceBareAnchorIDs(body[last:], lookup))
	return emptyParens.ReplaceAllString(out.String(), "")
}

func replaceBareAnchorIDs(seg string, lookup func(string) (*model.Anchor, *model.Book, error)) string {
	if !strings.Contains(seg, "a_") {
		return seg
	}
	return bareAnchorID.ReplaceAllStringFunc(seg, func(id string) string {
		if a, b, err := lookup(id); err == nil && a != nil && b != nil {
			return "[^" + id + "]"
		}
		return ""
	})
}

func hasSingleOuterPair(s string) bool {
	if !strings.HasPrefix(s, "“") || !strings.HasSuffix(s, "”") {
		return false
	}
	depth := 0
	for i, r := range s {
		switch r {
		case '“':
			depth++
		case '”':
			depth--
			if depth == 0 && i+utf8.RuneLen(r) < len(s) {
				return false
			}
		}
	}
	return depth == 0
}

func innerQuotesToSingle(s string) string {
	return strings.NewReplacer("“", "‘", "”", "’").Replace(s)
}
