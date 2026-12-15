package wiki

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/Lan-zk/ardea/internal/model"
)

var (
	reAnchorRef = regexp.MustCompile(`\[\^(a_[0-9a-f]{8})\]`)
	reWikiLink  = regexp.MustCompile(`\[\[([^\]|#]+)(?:#[^\]|]+)?(?:\|[^\]]+)?\]\]`)
)

// SectionBlock represents a top-level or H2 markdown section in a Wiki page.
type SectionBlock struct {
	Heading string
	Body    string // content under the heading (excluding heading line itself)
}

// ParsePage parses a Markdown Wiki page with YAML frontmatter.
func ParsePage(relPath, raw string) (*model.WikiPage, error) {
	fm := model.WikiFrontmatter{
		SectionHashes: make(map[string]string),
	}
	body := raw

	norm := strings.ReplaceAll(raw, "\r\n", "\n")
	if strings.HasPrefix(norm, "---\n") {
		rest := norm[4:]
		if idx := strings.Index(rest, "\n---\n"); idx >= 0 {
			yamlPart := rest[:idx]
			body = rest[idx+5:]
			if err := yaml.Unmarshal([]byte(yamlPart), &fm); err != nil {
				return nil, fmt.Errorf("parse frontmatter in %s: %w", relPath, err)
			}
			if fm.SectionHashes == nil {
				fm.SectionHashes = make(map[string]string)
			}
		}
	}

	slug := fm.Slug
	if slug == "" {
		base := filepath.Base(relPath)
		slug = strings.TrimSuffix(base, filepath.Ext(base))
		fm.Slug = slug
	}

	return &model.WikiPage{
		Slug:        slug,
		RelPath:     filepath.ToSlash(relPath),
		Frontmatter: fm,
		Body:        strings.TrimLeft(body, "\n"),
		RawMarkdown: raw,
		AnchorIDs:   ExtractAnchorIDs(body),
		WikiLinks:   ExtractWikiLinks(body),
	}, nil
}

// RenderPage serializes a WikiPage with deterministic YAML frontmatter and updated section hashes.
func RenderPage(fm model.WikiFrontmatter, body string) (string, error) {
	if fm.SectionHashes == nil {
		fm.SectionHashes = make(map[string]string)
	}
	if fm.UpdatedAt.IsZero() {
		fm.UpdatedAt = time.Now().UTC()
	}

	// Recompute section hashes from the final body so untouched sections match on next run.
	_, secs := SplitSections(body)
	newHashes := make(map[string]string, len(secs))
	for _, s := range secs {
		newHashes[s.Heading] = HashText(s.Body)
	}
	fm.SectionHashes = newHashes

	yamlBytes, err := yaml.Marshal(&fm)
	if err != nil {
		return "", fmt.Errorf("marshal frontmatter: %w", err)
	}

	var b strings.Builder
	b.WriteString("---\n")
	b.Write(yamlBytes)
	b.WriteString("---\n\n")
	b.WriteString(strings.TrimSpace(body))
	b.WriteString("\n")
	return b.String(), nil
}

// SplitSections splits Markdown body into an optional preamble (before first ##) and H2 sections.
func SplitSections(body string) (preamble string, sections []SectionBlock) {
	norm := strings.ReplaceAll(body, "\r\n", "\n")
	lines := strings.Split(norm, "\n")

	var preLines []string
	var cur *SectionBlock
	var curLines []string

	flush := func() {
		if cur == nil {
			return
		}
		cur.Body = strings.TrimSpace(strings.Join(curLines, "\n"))
		sections = append(sections, *cur)
		cur = nil
		curLines = nil
	}

	for _, line := range lines {
		if strings.HasPrefix(line, "## ") {
			flush()
			heading := strings.TrimSpace(strings.TrimPrefix(line, "## "))
			cur = &SectionBlock{Heading: heading}
			continue
		}
		if cur == nil {
			preLines = append(preLines, line)
		} else {
			curLines = append(curLines, line)
		}
	}
	flush()
	preamble = strings.TrimSpace(strings.Join(preLines, "\n"))
	return preamble, sections
}

// MergePreservingHumanSections compares existing page sections against stored section_hashes.
// Any section whose current hash differs from its stored hash (or the entire page if Locked==true)
// is treated as Human-Owned and preserved verbatim over machine-generated content.
func MergePreservingHumanSections(existing *model.WikiPage, generatedBody string) (mergedBody string, humanOwned []string) {
	if existing == nil {
		return generatedBody, nil
	}
	if existing.Frontmatter.Locked {
		return existing.Body, []string{"* (page locked)"}
	}

	_, oldSecs := SplitSections(existing.Body)
	oldByHeading := make(map[string]SectionBlock, len(oldSecs))
	for _, s := range oldSecs {
		oldByHeading[s.Heading] = s
	}

	genPre, genSecs := SplitSections(generatedBody)
	genByHeading := make(map[string]bool, len(genSecs))

	var outSecs []SectionBlock
	for _, gs := range genSecs {
		genByHeading[gs.Heading] = true
		oldSec, existed := oldByHeading[gs.Heading]
		if existed {
			storedHash := existing.Frontmatter.SectionHashes[gs.Heading]
			curHash := HashText(oldSec.Body)
			if storedHash != "" && curHash != storedHash {
				humanOwned = append(humanOwned, gs.Heading)
				outSecs = append(outSecs, oldSec)
				continue
			}
		}
		outSecs = append(outSecs, gs)
	}

	// Preserve any human-added custom H2 sections that were not in the generated template.
	for _, oldSec := range oldSecs {
		if !genByHeading[oldSec.Heading] {
			storedHash := existing.Frontmatter.SectionHashes[oldSec.Heading]
			if storedHash == "" || HashText(oldSec.Body) != storedHash {
				humanOwned = append(humanOwned, oldSec.Heading)
				outSecs = append(outSecs, oldSec)
			}
		}
	}

	var b strings.Builder
	if genPre != "" {
		b.WriteString(genPre)
		b.WriteString("\n\n")
	}
	for i, s := range outSecs {
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString("## ")
		b.WriteString(s.Heading)
		b.WriteString("\n\n")
		if s.Body != "" {
			b.WriteString(s.Body)
			b.WriteString("\n")
		}
	}
	return strings.TrimSpace(b.String()) + "\n", humanOwned
}

// HashText computes a stable SHA-256 hex digest of normalized whitespace/newlines in a section body.
func HashText(s string) string {
	norm := strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n"))
	sum := sha256.Sum256([]byte(norm))
	return "sha256:" + hex.EncodeToString(sum[:16])
}

// ExtractAnchorIDs returns deduplicated sorted anchor IDs cited as [^a_xxxxxxxx] in Markdown.
func ExtractAnchorIDs(md string) []string {
	matches := reAnchorRef.FindAllStringSubmatch(md, -1)
	seen := make(map[string]struct{}, len(matches))
	for _, m := range matches {
		if len(m) > 1 {
			seen[m[1]] = struct{}{}
		}
	}
	out := make([]string, 0, len(seen))
	for id := range seen {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// ExtractWikiLinks returns deduplicated sorted [[slug]] targets in Markdown.
func ExtractWikiLinks(md string) []string {
	matches := reWikiLink.FindAllStringSubmatch(md, -1)
	seen := make(map[string]struct{}, len(matches))
	for _, m := range matches {
		if len(m) > 1 {
			target := strings.TrimSpace(m[1])
			if target != "" {
				seen[target] = struct{}{}
			}
		}
	}
	out := make([]string, 0, len(seen))
	for t := range seen {
		out = append(out, t)
	}
	sort.Strings(out)
	return out
}

// AppendLog appends a timestamped markdown entry to wiki/log.md.
func AppendLog(wikiDir, action, summary string) error {
	logPath := filepath.Join(wikiDir, "log.md")
	entry := fmt.Sprintf("\n- **%s** `[%s]` %s\n", time.Now().UTC().Format("2006-01-02 15:04:05 UTC"), action, strings.TrimSpace(summary))
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.WriteString(entry)
	return err
}
