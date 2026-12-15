package anchor

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Lan-zk/ardea/internal/model"
	"golang.org/x/text/unicode/norm"
)

var marker = regexp.MustCompile(`\[\^?[0-9]+\]`)

func Normalize(raw string) (string, []model.Span) {
	var out strings.Builder
	var spans []model.Span
	// Normalize whole combining sequences. Superscripts lose their identity under NFKC.
	for i := 0; i < len(raw); {
		r, n := utf8.DecodeRuneInString(raw[i:])
		if strings.ContainsRune("¹²³⁴⁵⁶⁷⁸⁹⁰", r) {
			i += n
			continue
		}
		end := i + norm.NFKC.NextBoundaryInString(raw[i:], true)
		for _, c := range norm.NFKC.String(raw[i:end]) {
			if unicode.IsSpace(c) {
				continue
			}
			start := out.Len()
			out.WriteRune(c)
			spans = append(spans, model.Span{NormStart: start, NormEnd: out.Len(), RawStart: i, RawEnd: end})
		}
		i = end
	}
	s := out.String()
	matches := marker.FindAllStringIndex(s, -1)
	if len(matches) == 0 {
		return s, spans
	}
	var clean strings.Builder
	kept := spans[:0]
	for _, p := range spans {
		if len(matches) > 0 && p.NormStart >= matches[0][1] {
			matches = matches[1:]
		}
		if len(matches) > 0 && p.NormStart >= matches[0][0] {
			continue
		}
		clean.WriteString(s[p.NormStart:p.NormEnd])
		p.NormStart, p.NormEnd = clean.Len()-(p.NormEnd-p.NormStart), clean.Len()
		kept = append(kept, p)
	}
	return clean.String(), kept
}
