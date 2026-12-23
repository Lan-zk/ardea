package anchor

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Lan-zk/ardea/internal/model"
)

func attributionSnapshot(section model.Section, b model.Block) *model.AttributionSnapshot {
	return &model.AttributionSnapshot{
		Zone: section.Zone, Contributor: section.Contributor, ContributorRole: section.ContributorRole,
		BlockKind: b.Kind, RefByBlockID: b.RefByBlockID,
	}
}

func MintAnchor(doc *model.CanonicalDocument, sectionID, evidenceQuote string) (*model.Anchor, error) {
	a, _, err := MintAnchorChecked(doc, sectionID, evidenceQuote)
	return a, err
}

// MintAnchorChecked mints an anchor for the first verbatim match of evidenceQuote
// inside sectionID and returns the total number of non-overlapping matches across
// body blocks and footnotes of that section.
func MintAnchorChecked(doc *model.CanonicalDocument, sectionID, evidenceQuote string) (*model.Anchor, int, error) {
	q, _ := Normalize(evidenceQuote)
	if doc == nil || q == "" {
		return nil, 0, fmt.Errorf("missing document or empty quote")
	}
	var section model.Section
	var text strings.Builder
	for _, s := range doc.Sections {
		if s.SectionID == sectionID {
			section = s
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
	matchCount := 0
	var firstAnchor *model.Anchor
	for _, list := range [][]model.Block{doc.Blocks, doc.Footnotes} {
		for _, b := range list {
			if b.SectionID != sectionID {
				continue
			}
			base := offset
			offset += len(b.NormText)
			pos, exact, cnt := projectQuoteAndCount(b, q)
			if pos < 0 || cnt == 0 {
				continue
			}
			matchCount += cnt
			if firstAnchor == nil {
				at := base + pos
				before := []rune(text.String()[:at])
				after := []rune(text.String()[at+len(q):])
				hash := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%s|%d|%s", doc.Book.BookID, doc.Revision.RevisionID, sectionID, at, exact)))
				firstAnchor = &model.Anchor{
					AnchorID: fmt.Sprintf("a_%x", hash[:16]), BookID: doc.Book.BookID, RevisionID: doc.Revision.RevisionID,
					SectionID: sectionID, BlockID: b.BlockID, SectionPath: slices.Clone(section.HeadingPath), Attribution: attributionSnapshot(section, b), PageLabel: b.PageLabel,
					Exact: exact, Prefix: string(before[max(0, len(before)-40):]), Suffix: string(after[:min(40, len(after))]),
					NormOffsetHint: at, Status: model.AnchorActive, CreatedAt: time.Now().UTC(),
				}
			}
		}
	}
	if firstAnchor == nil {
		return nil, 0, fmt.Errorf("quote not found in section %q", sectionID)
	}
	return firstAnchor, matchCount, nil
}

// MintAnchorAt mints an anchor for an exact raw byte range inside a specific block.
// Unlike MintAnchor, it selects the requested occurrence instead of the first match.
func MintAnchorAt(doc *model.CanonicalDocument, blockID string, rawStart, rawEnd int) (*model.Anchor, error) {
	if doc == nil {
		return nil, fmt.Errorf("missing document")
	}
	if strings.TrimSpace(blockID) == "" {
		return nil, fmt.Errorf("empty block id")
	}
	targetIdx := -1
	inFootnotes := false
	for i := range doc.Blocks {
		if doc.Blocks[i].BlockID == blockID {
			targetIdx = i
			break
		}
	}
	if targetIdx < 0 {
		for i := range doc.Footnotes {
			if doc.Footnotes[i].BlockID == blockID {
				targetIdx = i
				inFootnotes = true
				break
			}
		}
	}
	if targetIdx < 0 {
		return nil, fmt.Errorf("block %q not found", blockID)
	}
	var b model.Block
	if inFootnotes {
		b = doc.Footnotes[targetIdx]
	} else {
		b = doc.Blocks[targetIdx]
	}
	if rawStart < 0 || rawEnd > len(b.RawText) || rawStart >= rawEnd {
		return nil, fmt.Errorf("invalid raw range [%d,%d) for block %q (len %d)", rawStart, rawEnd, blockID, len(b.RawText))
	}
	exact := b.RawText[rawStart:rawEnd]
	if !utf8.ValidString(exact) ||
		(rawStart > 0 && !utf8.RuneStart(b.RawText[rawStart])) ||
		(rawEnd < len(b.RawText) && !utf8.RuneStart(b.RawText[rawEnd])) {
		return nil, fmt.Errorf("raw range [%d,%d) in block %q is not on valid UTF-8 boundaries", rawStart, rawEnd, blockID)
	}
	q, _ := Normalize(exact)
	if q == "" {
		return nil, fmt.Errorf("selected text in block %q normalizes to empty quote", blockID)
	}

	localNorm, spans := Normalize(b.RawText)
	startNorm, endNorm := -1, -1
	for _, sp := range spans {
		if sp.RawStart >= rawStart && sp.RawEnd <= rawEnd {
			if startNorm < 0 {
				startNorm = sp.NormStart
			}
			endNorm = sp.NormEnd
		}
	}
	if startNorm < 0 || endNorm <= startNorm || endNorm > len(localNorm) || localNorm[startNorm:endNorm] != q {
		return nil, fmt.Errorf("selected range [%d,%d) in block %q does not align with normalized text", rawStart, rawEnd, blockID)
	}

	var secText strings.Builder
	base := -1
	for i := range doc.Blocks {
		blk := &doc.Blocks[i]
		if blk.SectionID != b.SectionID {
			continue
		}
		if !inFootnotes && i == targetIdx {
			base = secText.Len()
		}
		secText.WriteString(blockNormText(*blk))
	}
	for i := range doc.Footnotes {
		fn := &doc.Footnotes[i]
		if fn.SectionID != b.SectionID {
			continue
		}
		if inFootnotes && i == targetIdx {
			base = secText.Len()
		}
		secText.WriteString(blockNormText(*fn))
	}
	if base < 0 {
		return nil, fmt.Errorf("selected block %q not found in section text", blockID)
	}
	at := base + startNorm
	sectionText := secText.String()
	if at < 0 || at+len(q) > len(sectionText) || sectionText[at:at+len(q)] != q {
		return nil, fmt.Errorf("selected range in block %q does not align with section normalized text", blockID)
	}

	var section model.Section
	for _, s := range doc.Sections {
		if s.SectionID == b.SectionID {
			section = s
			break
		}
	}
	before := []rune(sectionText[:at])
	after := []rune(sectionText[at+len(q):])
	hash := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%s|%d|%s", doc.Book.BookID, doc.Revision.RevisionID, b.SectionID, at, exact)))
	return &model.Anchor{
		AnchorID: fmt.Sprintf("a_%x", hash[:16]), BookID: doc.Book.BookID, RevisionID: doc.Revision.RevisionID,
		SectionID: b.SectionID, BlockID: b.BlockID, SectionPath: slices.Clone(section.HeadingPath), Attribution: attributionSnapshot(section, b), PageLabel: b.PageLabel,
		Exact: exact, Prefix: string(before[max(0, len(before)-40):]), Suffix: string(after[:min(40, len(after))]),
		NormOffsetHint: at, Status: model.AnchorActive, CreatedAt: time.Now().UTC(),
	}, nil
}

func blockNormText(b model.Block) string {
	if b.NormText != "" {
		return b.NormText
	}
	norm, _ := Normalize(b.RawText)
	return norm
}

// A compatibility expansion such as ﬃ may contain a partial match that
// cannot be quoted verbatim. Continue to the next occurrence in that case.
func projectQuote(b model.Block, q string) (int, string) {
	pos, raw, _ := projectQuoteAndCount(b, q)
	return pos, raw
}

func projectQuoteAndCount(b model.Block, q string) (int, string, int) {
	spans := b.NormToRaw
	if len(spans) == 0 {
		_, spans = Normalize(b.RawText)
	}
	firstPos := -1
	firstRaw := ""
	count := 0
	for from := 0; from < len(b.NormText); {
		i := strings.Index(b.NormText[from:], q)
		if i < 0 {
			break
		}
		pos := from + i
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
			from = pos + 1
			continue
		}
		raw := b.RawText[start:end]
		if check, _ := Normalize(raw); check == q {
			if firstPos < 0 {
				firstPos = pos
				firstRaw = raw
			}
			count++
			from = pos + len(q)
			continue
		}
		from = pos + 1
	}
	return firstPos, firstRaw, count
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
