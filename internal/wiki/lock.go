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

	"github.com/Lan-zk/ardea/internal/anchor"
	"github.com/Lan-zk/ardea/internal/model"
)

var (
	reCitation   = regexp.MustCompile(`\[\^(a_[\w-]+)\]|\{\{quote:(a_[\w-]+)\}\}`)
	reDefinition = regexp.MustCompile(`(?m)^\[\^a_[\w-]+\]:[^\n]*(?:\n    [^\n]*)*(?:\n|$)`)
	reWikiLink   = regexp.MustCompile(`\[\[([^\]|#]+)(?:#[^\]|]+)?(?:\|[^\]]+)?\]\]`)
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
		AnchorIDs:   ExtractAnchorIDsWithMap(body, fm.Anchors),
		WikiLinks:   ExtractWikiLinks(body),
	}, nil
}

const preambleHashKey = "__preamble__"

func sectionHashKey(heading string, occurrence int) string {
	if occurrence == 0 {
		return heading
	}
	return fmt.Sprintf("%s#%d", heading, occurrence+1)
}

// RenderPage serializes a WikiPage with deterministic YAML frontmatter and updated section hashes.
func RenderPage(fm model.WikiFrontmatter, body string) (string, error) {
	if fm.UpdatedAt.IsZero() {
		fm.UpdatedAt = time.Now().UTC()
	}

	fm.SectionHashes = sectionHashes(body)
	return MarshalPage(fm, strings.TrimSpace(body))
}

// RenderHumanEditedPage retains the original baseline only for unchanged sections.
func RenderHumanEditedPage(existing *model.WikiPage, fm model.WikiFrontmatter, body string) (string, error) {
	var old map[string]string
	if existing != nil {
		old = sectionHashes(existing.Body)
	}
	fm.SectionHashes = sectionHashes(body)
	for key, hash := range fm.SectionHashes {
		owner := "human"
		if existing != nil && old[key] == hash && existing.Frontmatter.SectionHashes[key] != "" {
			owner = existing.Frontmatter.SectionHashes[key]
		}
		fm.SectionHashes[key] = owner
	}
	fm.UpdatedAt = time.Now().UTC()
	return MarshalPage(fm, body)
}

func sectionHashes(body string) map[string]string {
	pre, secs := SplitSections(body)
	newHashes := make(map[string]string, len(secs)+1)
	if pre != "" {
		newHashes[preambleHashKey] = HashText(pre)
	}
	seen := make(map[string]int, len(secs))
	for _, s := range secs {
		occ := seen[s.Heading]
		seen[s.Heading] = occ + 1
		newHashes[sectionHashKey(s.Heading, occ)] = HashText(s.Body)
	}
	return newHashes
}

// MarshalPage writes frontmatter without changing section ownership.
func MarshalPage(fm model.WikiFrontmatter, body string) (string, error) {
	yamlBytes, err := yaml.Marshal(&fm)
	if err != nil {
		return "", fmt.Errorf("marshal frontmatter: %w", err)
	}

	var b strings.Builder
	b.WriteString("---\n")
	b.Write(yamlBytes)
	b.WriteString("---\n\n")
	b.WriteString(body)
	if !strings.HasSuffix(body, "\n") {
		b.WriteString("\n")
	}
	return b.String(), nil
}

// SplitSections splits Markdown body into an optional preamble (before first ##) and H2 sections.
// Fenced code blocks (``` or ~~~) are skipped so literal "## " lines inside code are not treated as headings.
func SplitSections(body string) (preamble string, sections []SectionBlock) {
	norm := strings.ReplaceAll(body, "\r\n", "\n")
	lines := strings.Split(norm, "\n")

	var preLines []string
	var cur *SectionBlock
	var curLines []string
	var fence byte
	fenceLen := 0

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
		trimmed := strings.TrimLeft(line, " \t")
		if len(trimmed) >= 3 && (trimmed[0] == '`' || trimmed[0] == '~') {
			ch := trimmed[0]
			n := 0
			for n < len(trimmed) && trimmed[n] == ch {
				n++
			}
			if n >= 3 {
				if fence == 0 {
					fence, fenceLen = ch, n
				} else if fence == ch && n >= fenceLen && strings.TrimSpace(trimmed[n:]) == "" {
					fence, fenceLen = 0, 0
				}
			}
		}
		if fence == 0 && strings.HasPrefix(line, "## ") {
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

// IsPreambleHumanOwned reports whether a non-empty preamble lacks a matching machine baseline hash.
func IsPreambleHumanOwned(existing *model.WikiPage, preamble string) bool {
	if existing == nil || strings.TrimSpace(preamble) == "" {
		return false
	}
	stored := existing.Frontmatter.SectionHashes[preambleHashKey]
	return stored == "" || stored == "human" || HashText(preamble) != stored
}

// IsSectionHumanOwned reports whether a section lacks a matching machine baseline hash.
func IsSectionHumanOwned(existing *model.WikiPage, heading string, occ int, body string) bool {
	if existing == nil {
		return false
	}
	key := sectionHashKey(heading, occ)
	stored := existing.Frontmatter.SectionHashes[key]
	if stored == "" && occ > 0 {
		stored = existing.Frontmatter.SectionHashes[heading]
	}
	return stored == "" || stored == "human" || HashText(body) != stored
}

// HasHumanEdits reports whether existing contains a locked flag, any section/preamble
// marked "human", or any section/preamble whose current hash differs from its stored machine hash.
func HasHumanEdits(existing *model.WikiPage) bool {
	if existing == nil {
		return false
	}
	if existing.Frontmatter.Locked {
		return true
	}
	for _, owner := range existing.Frontmatter.SectionHashes {
		if owner == "human" {
			return true
		}
	}
	oldPre, oldSecs := SplitSections(existing.Body)
	if IsPreambleHumanOwned(existing, oldPre) {
		return true
	}
	seen := make(map[string]int, len(oldSecs))
	for _, s := range oldSecs {
		occ := seen[s.Heading]
		seen[s.Heading] = occ + 1
		if IsSectionHumanOwned(existing, s.Heading, occ, s.Body) {
			return true
		}
	}
	return false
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

	oldPre, oldSecs := SplitSections(existing.Body)
	oldByKey := make(map[string]SectionBlock, len(oldSecs))
	oldSeen := make(map[string]int, len(oldSecs))
	oldKeys := make([]string, len(oldSecs))
	for i, s := range oldSecs {
		occ := oldSeen[s.Heading]
		oldSeen[s.Heading] = occ + 1
		key := sectionHashKey(s.Heading, occ)
		oldKeys[i] = key
		oldByKey[key] = s
	}

	genPre, genSecs := SplitSections(generatedBody)
	outPre := genPre
	if IsPreambleHumanOwned(existing, oldPre) {
		outPre = oldPre
		humanOwned = append(humanOwned, preambleHashKey)
	}

	genByKey := make(map[string]bool, len(genSecs))
	genSeen := make(map[string]int, len(genSecs))
	var outSecs []SectionBlock
	for _, gs := range genSecs {
		occ := genSeen[gs.Heading]
		genSeen[gs.Heading] = occ + 1
		key := sectionHashKey(gs.Heading, occ)
		genByKey[key] = true
		if oldSec, existed := oldByKey[key]; existed && IsSectionHumanOwned(existing, gs.Heading, occ, oldSec.Body) {
			humanOwned = append(humanOwned, key)
			outSecs = append(outSecs, oldSec)
			continue
		}
		outSecs = append(outSecs, gs)
	}

	// Preserve any human-added custom H2 sections that were not in the generated template.
	oldOcc := make(map[string]int, len(oldSecs))
	for i, oldSec := range oldSecs {
		occ := oldOcc[oldSec.Heading]
		oldOcc[oldSec.Heading] = occ + 1
		key := oldKeys[i]
		if !genByKey[key] && IsSectionHumanOwned(existing, oldSec.Heading, occ, oldSec.Body) {
			humanOwned = append(humanOwned, key)
			outSecs = append(outSecs, oldSec)
		}
	}

	var b strings.Builder
	if outPre != "" {
		b.WriteString(outPre)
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

// ExtractAnchorIDs returns deduplicated sorted anchor IDs cited as [^a_...] in Markdown.
func ExtractAnchorIDs(md string) []string {
	return ExtractAnchorIDsWithMap(md, nil)
}

// CitationBody resolves managed footnotes without treating their definitions as citations.
func CitationBody(md string, anchors map[string]string) string {
	return reDefinition.ReplaceAllString(anchor.ExpandNumberedCitations(md, anchors), "")
}

// ExtractAnchorIDsWithMap includes raw quotes and managed numbered references.
func ExtractAnchorIDsWithMap(md string, anchors map[string]string) []string {
	seen := make(map[string]struct{})
	for _, m := range reCitation.FindAllStringSubmatch(CitationBody(md, anchors), -1) {
		seen[m[1]+m[2]] = struct{}{}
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
