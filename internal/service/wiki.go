package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/wiki"
	"gopkg.in/yaml.v3"
)

func (s *Service) SaveWikiPage(ctx context.Context, slug, newBody string) (*model.WikiPage, error) {
	unlock, err := library.AcquireLock(ctx, s.Lib.Root)
	if err != nil {
		return nil, err
	}
	defer unlock()
	existing, err := wiki.ReadWikiPage(s.Lib, slug)
	if err != nil {
		return nil, err
	}
	rendered, err := wiki.RenderHumanEditedPage(existing, existing.Frontmatter, newBody)
	if err != nil {
		return nil, err
	}
	return s.writeWikiPage(ctx, existing.RelPath, rendered)
}

func (s *Service) ToggleWikiLock(ctx context.Context, slug string, locked bool) (*model.WikiPage, error) {
	unlock, err := library.AcquireLock(ctx, s.Lib.Root)
	if err != nil {
		return nil, err
	}
	defer unlock()
	existing, err := wiki.ReadWikiPage(s.Lib, slug)
	if err != nil {
		return nil, err
	}
	existing.Frontmatter.Locked = locked
	existing.Frontmatter.UpdatedAt = time.Now().UTC()
	rendered, err := wiki.MarshalPage(existing.Frontmatter, existing.Body)
	if err != nil {
		return nil, err
	}
	return s.writeWikiPage(ctx, existing.RelPath, rendered)
}

var noteMessageID = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

func (s *Service) SaveThreadNoteToWiki(ctx context.Context, threadID, msgID, title, markdown string) (*model.WikiPage, error) {
	if !noteMessageID.MatchString(msgID) {
		return nil, errors.New("invalid message ID")
	}
	unlock, err := library.AcquireLock(ctx, s.Lib.Root)
	if err != nil {
		return nil, err
	}
	defer unlock()
	rel := "notes/thread-" + msgID + ".md"
	if existing, done, err := s.checkExistingThreadNoteLocked(rel, markdown); err != nil {
		return nil, err
	} else if done {
		return existing, nil
	}
	fm := model.WikiFrontmatter{Title: title, Slug: "thread-" + msgID, PageType: "note", Locked: true, UpdatedAt: time.Now().UTC()}
	rendered, err := wiki.RenderHumanEditedPage(nil, fm, markdown)
	if err != nil {
		return nil, err
	}
	page, err := s.writeWikiPage(ctx, rel, rendered)
	if err != nil {
		return nil, err
	}
	if err := s.indexAndLogThreadNote(fm.Slug, fm.Title); err != nil {
		return nil, err
	}
	return page, nil
}

func (s *Service) indexAndLogThreadNote(slug, title string) error {
	if s.Lib == nil || slug == "" {
		return nil
	}
	indexPath := filepath.Join(s.Lib.WikiDir(), "index.md")
	data, err := os.ReadFile(indexPath)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	content := string(data)
	locked := false
	if strings.TrimSpace(content) != "" {
		if page, pErr := wiki.ParsePage("index.md", content); pErr == nil && page.Frontmatter.Locked {
			locked = true
		}
	}
	if !locked && !strings.Contains(content, "[["+slug+"]]") && !strings.Contains(content, "[["+slug+"|") {
		if content == "" {
			content = "# 知识地图（Knowledge Map）\n"
		}
		if !strings.HasSuffix(content, "\n") {
			content += "\n"
		}
		const heading = "## 问答沉淀\n"
		pos := strings.Index("\n"+content, "\n"+heading)
		if pos < 0 {
			content += "\n" + heading
		}
		end := len(content)
		if pos >= 0 {
			start := pos + len(heading) - 1
			if next := strings.Index(content[start:], "\n## "); next >= 0 {
				end = start + next
			}
		}
		content = content[:end] + fmt.Sprintf("\n- [[%s]] %s\n", slug, title) + content[end:]
		if err := writeBytesAtomic(indexPath, []byte(content)); err != nil {
			return err
		}
	}
	return wiki.AppendLog(s.Lib.WikiDir(), "note", fmt.Sprintf("保存研究笔记 [[%s]]：%s", slug, title))
}

func (s *Service) checkExistingThreadNoteLocked(rel, incomingBody string) (*model.WikiPage, bool, error) {
	data, err := os.ReadFile(filepath.Join(s.Lib.WikiDir(), filepath.FromSlash(rel)))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	existing, pErr := wiki.ParsePage(rel, string(data))
	if pErr != nil {
		return nil, false, fmt.Errorf("existing note %s cannot be parsed cleanly: %w", rel, pErr)
	}
	if strings.TrimSpace(existing.Body) == strings.TrimSpace(incomingBody) {
		return existing, true, nil
	}
	return nil, false, fmt.Errorf("wiki note %q already exists with different content; refusing to overwrite human edits", existing.Slug)
}

// The caller holds the library lock through both file replacement and backlink sync.
func (s *Service) writeWikiPage(ctx context.Context, rel, rendered string) (*model.WikiPage, error) {
	if err := writeBytesAtomic(filepath.Join(s.Lib.WikiDir(), filepath.FromSlash(rel)), []byte(rendered)); err != nil {
		return nil, err
	}
	page, err := wiki.ParsePage(rel, rendered)
	if err != nil {
		return nil, err
	}
	if err := wiki.SyncWikiPage(ctx, s.Meta, page); err != nil {
		_ = wiki.MarkPendingWikiSync(s.Lib, rel)
		return nil, err
	}
	return page, nil
}

func (s *Service) AddCurationMerge(ctx context.Context, canonical, alias string) error {
	canonical, alias = strings.TrimSpace(canonical), strings.TrimSpace(alias)
	if canonical == "" || alias == "" || canonical == alias {
		return errors.New("merge requires two distinct non-empty names")
	}
	unlock, err := library.AcquireLock(ctx, s.Lib.Root)
	if err != nil {
		return err
	}
	defer unlock()
	path := filepath.Join(s.Lib.Root, "curation", "merges.yaml")
	var merges model.CurationMerges
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := yaml.Unmarshal(data, &merges); err != nil {
		return err
	}
	pair := []string{canonical, alias}
	for _, existing := range merges.ForceMerge {
		if slices.Equal(existing, pair) {
			s.Lib.Merges = merges
			return nil
		}
	}
	merges.ForceMerge = append(merges.ForceMerge, pair)
	data, err = yaml.Marshal(merges)
	if err != nil {
		return err
	}
	if err := writeBytesAtomic(path, data); err != nil {
		return err
	}
	s.Lib.Merges = merges
	s.syncBleveCuration()
	return nil
}

var nonSlugASCII = regexp.MustCompile(`[^a-z0-9]+`)

func (s *Service) wikiDirForType(pageType string) string {
	pt := strings.ToLower(strings.TrimSpace(pageType))
	if s.Lib != nil {
		for _, schema := range s.Lib.PageTypes {
			if strings.EqualFold(schema.Type, pt) && strings.TrimSpace(schema.Directory) != "" {
				return strings.TrimSpace(schema.Directory)
			}
		}
	}
	switch pt {
	case "concept":
		return "concepts"
	case "topic":
		return "topics"
	case "person", "place", "event", "work":
		return "entities"
	case "source":
		return "sources"
	case "claim":
		return "claims"
	default:
		return "notes"
	}
}

func uniqueManualWikiSlug(lib *library.Library, title, pageType string) (string, error) {
	base := nonSlugASCII.ReplaceAllString(strings.ToLower(strings.TrimSpace(title)), "-")
	base = strings.Trim(base, "-")
	if len(base) > 36 {
		base = strings.Trim(base[:36], "-")
	}
	if base == "" {
		pt := strings.ToLower(strings.TrimSpace(pageType))
		if pt == "" {
			pt = "note"
		}
		base = pt
	}
	if base == "index" || base == "log" {
		base = "page-" + base
	}
	if _, err := wiki.ReadWikiPage(lib, base); errors.Is(err, os.ErrNotExist) {
		return base, nil
	}
	for range 8 {
		var buf [4]byte
		if _, err := rand.Read(buf[:]); err != nil {
			return "", err
		}
		cand := base + "-" + hex.EncodeToString(buf[:])
		if _, err := wiki.ReadWikiPage(lib, cand); errors.Is(err, os.ErrNotExist) {
			return cand, nil
		}
	}
	return "", errors.New("could not allocate unique wiki slug")
}

// CreateWikiPage creates a new human-authored (locked) Wiki page on disk and syncs its links.
func (s *Service) CreateWikiPage(ctx context.Context, title, pageType, body string) (*model.WikiPage, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		return nil, errors.New("wiki page title cannot be empty")
	}
	pageType = strings.ToLower(strings.TrimSpace(pageType))
	if pageType == "" {
		pageType = "note"
	}
	unlock, err := library.AcquireLock(ctx, s.Lib.Root)
	if err != nil {
		return nil, err
	}
	defer unlock()
	slug, err := uniqueManualWikiSlug(s.Lib, title, pageType)
	if err != nil {
		return nil, err
	}
	dir := s.wikiDirForType(pageType)
	rel := filepath.ToSlash(filepath.Join(dir, slug+".md"))
	if strings.TrimSpace(body) == "" {
		body = fmt.Sprintf("## %s\n\n在此补充笔记内容，可用 `[[概念名]]` 建立双向链接。\n", title)
	}
	fm := model.WikiFrontmatter{
		Title:     title,
		Slug:      slug,
		PageType:  pageType,
		Locked:    true,
		UpdatedAt: time.Now().UTC(),
	}
	rendered, err := wiki.RenderHumanEditedPage(nil, fm, body)
	if err != nil {
		return nil, err
	}
	page, err := s.writeWikiPage(ctx, rel, rendered)
	if err != nil {
		return nil, err
	}
	_ = wiki.AppendLog(s.Lib.WikiDir(), "create", fmt.Sprintf("新建 Wiki 页面 [[%s]]：%s", slug, title))
	return page, nil
}

// RenameWikiPage updates a Wiki page's title while preserving its slug, file path, and links.
func (s *Service) RenameWikiPage(ctx context.Context, slug, newTitle string) (*model.WikiPage, error) {
	newTitle = strings.TrimSpace(newTitle)
	if newTitle == "" {
		return nil, errors.New("wiki page title cannot be empty")
	}
	unlock, err := library.AcquireLock(ctx, s.Lib.Root)
	if err != nil {
		return nil, err
	}
	defer unlock()
	existing, err := wiki.ReadWikiPage(s.Lib, slug)
	if err != nil {
		return nil, err
	}
	existing.Frontmatter.Title = newTitle
	existing.Frontmatter.UpdatedAt = time.Now().UTC()
	rendered, err := wiki.MarshalPage(existing.Frontmatter, existing.Body)
	if err != nil {
		return nil, err
	}
	page, err := s.writeWikiPage(ctx, existing.RelPath, rendered)
	if err != nil {
		return nil, err
	}
	_ = wiki.AppendLog(s.Lib.WikiDir(), "rename", fmt.Sprintf("重命名 Wiki 页面 [[%s]]：%s", existing.Slug, newTitle))
	return page, nil
}

// DeleteWikiPage deletes a non-system Wiki page file and removes its SQLite link/backlink index entries.
func (s *Service) DeleteWikiPage(ctx context.Context, slug string) error {
	slug = strings.TrimSpace(slug)
	if slug == "" {
		return errors.New("empty wiki slug")
	}
	if slug == "index" || slug == "log" {
		return errors.New("cannot delete system wiki page")
	}
	unlock, err := library.AcquireLock(ctx, s.Lib.Root)
	if err != nil {
		return err
	}
	defer unlock()
	existing, err := wiki.ReadWikiPage(s.Lib, slug)
	if err != nil {
		return err
	}
	normRel := filepath.ToSlash(strings.TrimPrefix(existing.RelPath, "./"))
	if normRel == "index.md" || normRel == "log.md" || existing.Slug == "index" || existing.Slug == "log" {
		return errors.New("cannot delete system wiki page")
	}
	targetPath := filepath.Join(s.Lib.WikiDir(), filepath.FromSlash(existing.RelPath))
	if err := os.Remove(targetPath); err != nil {
		return err
	}
	if s.Meta != nil {
		if err := s.Meta.ReplaceWikiLinks(ctx, existing.Slug, nil, nil); err != nil {
			return err
		}
	}
	_ = wiki.AppendLog(s.Lib.WikiDir(), "delete", fmt.Sprintf("删除 Wiki 页面 [[%s]]：%s", existing.Slug, existing.Frontmatter.Title))
	return nil
}


// syncBleveCuration pushes curation changes (aliases dictionary, disambiguate
// rules, section concepts) into an already-open lexical index without waiting
// for a restart/reindex.
func (s *Service) syncBleveCuration() {
	if s == nil || s.Lexical == nil || s.Lib == nil {
		return
	}
	var terms []string
	for canonical, aliases := range s.Lib.Aliases.Aliases {
		terms = append(terms, canonical)
		terms = append(terms, aliases...)
	}
	if len(terms) > 0 {
		s.Lexical.AddTerms(terms)
	}
	syncBleveDisambiguation(s.Lib, s.Lexical)
}

// AddCurationAlias records canonical -> alias in curation/aliases.yaml.
func (s *Service) AddCurationAlias(ctx context.Context, canonical, alias string) error {
	canonical, alias = strings.TrimSpace(canonical), strings.TrimSpace(alias)
	if canonical == "" || alias == "" || canonical == alias {
		return errors.New("alias requires two distinct non-empty names")
	}
	unlock, err := library.AcquireLock(ctx, s.Lib.Root)
	if err != nil {
		return err
	}
	defer unlock()
	path := filepath.Join(s.Lib.Root, "curation", "aliases.yaml")
	var aliases model.CurationAliases
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := yaml.Unmarshal(data, &aliases); err != nil {
		return err
	}
	if aliases.Aliases == nil {
		aliases.Aliases = map[string][]string{}
	}
	existing := aliases.Aliases[canonical]
	if !slices.Contains(existing, alias) {
		aliases.Aliases[canonical] = append(existing, alias)
	}
	out, err := yaml.Marshal(aliases)
	if err != nil {
		return err
	}
	if err := writeBytesAtomic(path, out); err != nil {
		return err
	}
	s.Lib.Aliases = aliases
	s.syncBleveCuration()
	return nil
}

// AddCurationDoNotMerge records a do_not_merge pair in curation/merges.yaml.
func (s *Service) AddCurationDoNotMerge(ctx context.Context, termA, termB string) error {
	termA, termB = strings.TrimSpace(termA), strings.TrimSpace(termB)
	if termA == "" || termB == "" || termA == termB {
		return errors.New("do_not_merge requires two distinct non-empty names")
	}
	unlock, err := library.AcquireLock(ctx, s.Lib.Root)
	if err != nil {
		return err
	}
	defer unlock()
	path := filepath.Join(s.Lib.Root, "curation", "merges.yaml")
	var merges model.CurationMerges
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := yaml.Unmarshal(data, &merges); err != nil {
		return err
	}
	pair := []string{termA, termB}
	for _, existing := range merges.DoNotMerge {
		if slices.Equal(existing, pair) {
			s.Lib.Merges = merges
			return nil
		}
	}
	merges.DoNotMerge = append(merges.DoNotMerge, pair)
	out, err := yaml.Marshal(merges)
	if err != nil {
		return err
	}
	if err := writeBytesAtomic(path, out); err != nil {
		return err
	}
	s.Lib.Merges = merges
	s.syncBleveCuration()
	return nil
}

// RemoveCurationRule deletes one alias, force_merge, do_not_merge, or disambiguate rule.
func (s *Service) RemoveCurationRule(ctx context.Context, kind, title string) error {
	kind = strings.TrimSpace(kind)
	title = strings.TrimSpace(title)
	if kind == "" || title == "" {
		return errors.New("curation rule kind and title are required")
	}
	unlock, err := library.AcquireLock(ctx, s.Lib.Root)
	if err != nil {
		return err
	}
	defer unlock()

	if kind == "alias" {
		path := filepath.Join(s.Lib.Root, "curation", "aliases.yaml")
		var aliases model.CurationAliases
		data, err := os.ReadFile(path)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if err := yaml.Unmarshal(data, &aliases); err != nil {
			return err
		}
		if aliases.Aliases == nil {
			return nil
		}
		if _, ok := aliases.Aliases[title]; !ok {
			return fmt.Errorf("alias rule %q not found", title)
		}
		delete(aliases.Aliases, title)
		out, err := yaml.Marshal(aliases)
		if err != nil {
			return err
		}
		if err := writeBytesAtomic(path, out); err != nil {
			return err
		}
		s.Lib.Aliases = aliases
		return nil
	}

	path := filepath.Join(s.Lib.Root, "curation", "merges.yaml")
	var merges model.CurationMerges
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := yaml.Unmarshal(data, &merges); err != nil {
		return err
	}
	removed := false
	switch kind {
	case "merge":
		var kept [][]string
		for _, g := range merges.ForceMerge {
			if !removed && strings.Join(g, " → ") == title {
				removed = true
				continue
			}
			kept = append(kept, g)
		}
		merges.ForceMerge = kept
	case "do_not_merge":
		var kept [][]string
		for _, g := range merges.DoNotMerge {
			if !removed && strings.Join(g, " ≠ ") == title {
				removed = true
				continue
			}
			kept = append(kept, g)
		}
		merges.DoNotMerge = kept
	case "disambiguate":
		var kept []model.ConceptDisambiguateRule
		for _, d := range merges.Disambiguate {
			if !removed && d.Term == title {
				removed = true
				continue
			}
			kept = append(kept, d)
		}
		merges.Disambiguate = kept
	default:
		return fmt.Errorf("unknown curation rule kind %q", kind)
	}
	if !removed {
		return fmt.Errorf("curation rule %s:%q not found", kind, title)
	}
	out, err := yaml.Marshal(merges)
	if err != nil {
		return err
	}
	if err := writeBytesAtomic(path, out); err != nil {
		return err
	}
	s.Lib.Merges = merges
	s.syncBleveCuration()
	return nil
}
