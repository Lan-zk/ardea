package anchor

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Lan-zk/ardea/internal/model"
)

func MintAnchor(doc *model.CanonicalDocument, sectionID, evidenceQuote string) (*model.Anchor, error) {
	q, _ := Normalize(evidenceQuote)
	if doc == nil || q == "" {
		return nil, fmt.Errorf("missing document or empty quote")
	}
	var path []string
	var text strings.Builder
	for _, s := range doc.Sections {
		if s.SectionID == sectionID {
			path = s.HeadingPath
			break
		}
	}
	for _, b := range doc.Blocks {
		if b.SectionID == sectionID {
			text.WriteString(b.NormText)
		}
	}
	for _, fn := range doc.Footnotes {
		if fn.SectionID == sectionID {
			text.WriteString(fn.NormText)
		}
	}
	offset := 0
	for _, list := range [][]model.Block{doc.Blocks, doc.Footnotes} {
		for _, b := range list {
			if b.SectionID != sectionID {
				continue
			}
			base := offset
			offset += len(b.NormText)
			pos, exact := projectQuote(b, q)
			if pos < 0 {
				continue
			}
			at := base + pos
			before := []rune(text.String()[:at])
			after := []rune(text.String()[at+len(q):])
			hash := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%s|%d|%s", doc.Book.BookID, doc.Revision.RevisionID, sectionID, at, exact)))
			return &model.Anchor{
				AnchorID: fmt.Sprintf("a_%x", hash[:16]), BookID: doc.Book.BookID, RevisionID: doc.Revision.RevisionID,
				SectionID: sectionID, BlockID: b.BlockID, SectionPath: slices.Clone(path), PageLabel: b.PageLabel,
				Exact: exact, Prefix: string(before[max(0, len(before)-40):]), Suffix: string(after[:min(40, len(after))]),
				NormOffsetHint: at, Status: model.AnchorActive, CreatedAt: time.Now().UTC(),
			}, nil
		}
	}
	return nil, fmt.Errorf("quote not found in section %q", sectionID)
}

// A compatibility expansion such as ﬃ may contain a partial match that
// cannot be quoted verbatim. Continue to the next occurrence in that case.
func projectQuote(b model.Block, q string) (int, string) {
	spans := b.NormToRaw
	if len(spans) == 0 {
		_, spans = Normalize(b.RawText)
	}
	for from := 0; from < len(b.NormText); {
		i := strings.Index(b.NormText[from:], q)
		if i < 0 {
			break
		}
		pos := from + i
		from = pos + 1
		start, end := -1, -1
		for len(spans) > 0 && spans[0].NormStart < pos {
			spans = spans[1:]
		}
		for _, p := range spans {
			if p.NormStart == pos {
				start = p.RawStart
			}
			if p.NormEnd >= pos+len(q) {
				end = p.RawEnd
				break
			}
		}
		if start < 0 || end <= start || end > len(b.RawText) {
			continue
		}
		raw := b.RawText[start:end]
		if check, _ := Normalize(raw); check == q {
			return pos, raw
		}
	}
	return -1, ""
}

func VerifyAnchor(doc *model.CanonicalDocument, a model.Anchor) bool {
	if a.AnchorID == "" || a.Status != model.AnchorActive {
		return false
	}
	b, err := MintAnchor(doc, a.SectionID, a.Exact)
	return err == nil &&
		a.BookID == b.BookID && a.RevisionID == b.RevisionID && a.BlockID == b.BlockID &&
		a.Exact == b.Exact && a.Prefix == b.Prefix && a.Suffix == b.Suffix &&
		a.PageLabel == b.PageLabel && a.NormOffsetHint == b.NormOffsetHint && slices.Equal(a.SectionPath, b.SectionPath)
}

// VerifyQuoteInBlock checks that an active anchor's Exact text still projects verbatim
// inside its referenced block (or section if BlockID is empty) in doc, without requiring
// identical surrounding Prefix/Suffix/NormOffsetHint metadata.
func VerifyQuoteInBlock(doc *model.CanonicalDocument, a model.Anchor) bool {
	if doc == nil || a.AnchorID == "" || a.Status != model.AnchorActive || a.Exact == "" {
		return false
	}
	if a.BookID != "" && doc.Book.BookID != "" && a.BookID != doc.Book.BookID {
		return false
	}
	if a.RevisionID != "" && doc.Revision.RevisionID != "" && a.RevisionID != doc.Revision.RevisionID {
		return false
	}
	normQ, _ := Normalize(a.Exact)
	if normQ == "" {
		return false
	}
	for _, list := range [][]model.Block{doc.Blocks, doc.Footnotes} {
		for _, b := range list {
			if a.BlockID != "" && b.BlockID != a.BlockID {
				continue
			}
			if a.BlockID == "" && a.SectionID != "" && b.SectionID != a.SectionID {
				continue
			}
			if off, raw := projectQuote(b, normQ); off >= 0 && raw == a.Exact {
				return true
			}
		}
	}
	return false
}
