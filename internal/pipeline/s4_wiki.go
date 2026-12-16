package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Lan-zk/ardea/internal/anchor"
	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/wiki"
	"gopkg.in/yaml.v3"
)

func readPage(lib *library.Library, rel string) (*model.WikiPage, error) {
	data, err := os.ReadFile(filepath.Join(lib.WikiDir(), rel))
	if err != nil {
		return nil, err
	}
	return wiki.ParsePage(rel, string(data))
}

func ListWikiPages(lib *library.Library) ([]model.WikiPage, error) {
	var pages []model.WikiPage
	root := lib.WikiDir()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || filepath.Ext(path) != ".md" {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		p, err := readPage(lib, rel)
		if err != nil {
			return err
		}
		pages = append(pages, *p)
		return nil
	})
	return pages, err
}

func ReadWikiPage(lib *library.Library, slug string) (*model.WikiPage, error) {
	pages, err := ListWikiPages(lib)
	if err != nil {
		return nil, err
	}
	for i := range pages {
		if pages[i].Slug == slug {
			return &pages[i], nil
		}
	}
	return nil, fmt.Errorf("wiki page %q: %w", slug, os.ErrNotExist)
}

func (e *Engine) RebuildPage(ctx context.Context, slug string) error {
	if slug == "" {
		return errors.New("empty page slug")
	}
	tree, err := e.LoadMap(ctx)
	if err != nil {
		return err
	}
	cards, err := e.readCards(ctx)
	if err != nil {
		return err
	}
	return e.newBuild(BuildOptions{ForceRebuild: true}).compile(ctx, cards, tree, slug)
}

func (e *Engine) RebuildWikiPage(ctx context.Context, slug string) (*model.WikiPage, error) {
	if err := e.RebuildPage(ctx, slug); err != nil {
		return nil, err
	}
	return ReadWikiPage(e.Lib, slug)
}

type pageSpec struct {
	fm    model.WikiFrontmatter
	cards []model.SectionCard
}

func pageCards(cards []model.SectionCard, concepts []model.Concept) map[string][]model.SectionCard {
	groups := map[string][]model.SectionCard{}
	lookup := conceptLookup(concepts)
	topics := map[string]string{}
	for _, c := range concepts {
		topics[c.ConceptID] = c.TopicID
	}
	for _, card := range cards {
		groups[card.BookID] = append(groups[card.BookID], card)
		seen := map[string]bool{}
		for _, id := range cardConcepts(card, lookup) {
			groups[id] = append(groups[id], card)
			topic := topics[id]
			if !seen[topic] {
				groups[topic] = append(groups[topic], card)
				seen[topic] = true
			}
		}
	}
	return groups
}

func (b *build) pages(ctx context.Context, cards []model.SectionCard, tree *MapTree) ([]pageSpec, error) {
	books, err := b.Meta.ListBooks(ctx)
	if err != nil {
		return nil, err
	}
	groups := pageCards(cards, tree.Concepts)
	var out []pageSpec
	for _, book := range books {
		if group := groups[book.BookID]; len(group) > 0 {
			out = append(out, pageSpec{model.WikiFrontmatter{Slug: book.BookID, PageType: "source", Title: book.Title}, group})
		}
	}
	concepts := slices.Clone(tree.Concepts)
	topicsList := slices.Clone(tree.Topics)
	if b.opts.Mode == "preview" {
		slices.SortFunc(concepts, func(a, c model.Concept) int {
			if diff := len(groups[c.ConceptID]) - len(groups[a.ConceptID]); diff != 0 {
				return diff
			}
			return strings.Compare(a.ConceptID, c.ConceptID)
		})
		if len(concepts) > 5 {
			concepts = concepts[:5]
		}
		slices.SortFunc(topicsList, func(a, c TopicCluster) int {
			if diff := len(groups[c.TopicID]) - len(groups[a.TopicID]); diff != 0 {
				return diff
			}
			return strings.Compare(a.TopicID, c.TopicID)
		})
		if len(topicsList) > 3 {
			topicsList = topicsList[:3]
		}
	}
	for _, c := range concepts {
		kind := c.Kind
		if _, ok := b.Lib.PageTypes[kind]; !ok {
			kind = "concept"
		}
		out = append(out, pageSpec{model.WikiFrontmatter{Slug: c.ConceptID, PageType: kind, Title: c.Canonical, Topic: c.TopicID, Concepts: []string{c.ConceptID}}, groups[c.ConceptID]})
	}
	for _, t := range topicsList {
		out = append(out, pageSpec{model.WikiFrontmatter{Slug: t.TopicID, PageType: "topic", Title: t.Title, Topic: t.TopicID, Concepts: t.ConceptIDs}, groups[t.TopicID]})
	}
	return out, nil
}

// Prefer underrepresented books, breaking ties by unseen author stances.
func sample(cards []model.SectionCard, limit int) []model.SectionCard {
	if limit <= 0 || len(cards) <= limit {
		return cards
	}
	remaining := slices.Clone(cards)
	books := map[string]int{}
	seen := map[model.AuthorStance]bool{}
	var out []model.SectionCard
	for len(out) < limit {
		best, gain := 0, -1
		for i, c := range remaining {
			fresh := map[model.AuthorStance]bool{}
			for _, claim := range c.Claims {
				if !seen[claim.AuthorStance] {
					fresh[claim.AuthorStance] = true
				}
			}
			count, lowest := books[c.BookID], books[remaining[best].BookID]
			if count < lowest || (count == lowest && len(fresh) > gain) {
				best, gain = i, len(fresh)
			}
		}
		c := remaining[best]
		out = append(out, c)
		books[c.BookID]++
		for _, claim := range c.Claims {
			seen[claim.AuthorStance] = true
		}
		remaining = slices.Delete(remaining, best, best+1)
	}
	return out
}

type availableLink struct {
	Slug     string `json:"slug"`
	Title    string `json:"title"`
	PageType string `json:"page_type"`
}

func (b *build) compile(ctx context.Context, cards []model.SectionCard, tree *MapTree, slug string) error {
	pages, err := b.pages(ctx, cards, tree)
	if err != nil {
		return err
	}
	if slug != "" {
		pages = slices.DeleteFunc(pages, func(p pageSpec) bool { return p.fm.Slug != slug })
		if len(pages) == 0 {
			return fmt.Errorf("no compilation inputs for %q: %w", slug, os.ErrNotExist)
		}
	}
	existing, err := ListWikiPages(b.Lib)
	if err != nil {
		return err
	}
	var links []availableLink
	seen := map[string]bool{}
	for _, p := range pages {
		if schema, ok := b.Lib.PageTypes[p.fm.PageType]; ok {
			links = append(links, availableLink{p.fm.Slug, schema.TitlePrefix + p.fm.Title, p.fm.PageType})
			seen[p.fm.Slug] = true
		}
	}
	for _, p := range existing {
		if !seen[p.Slug] {
			links = append(links, availableLink{p.Slug, p.Frontmatter.Title, p.Frontmatter.PageType})
		}
	}
	b.opts.ProgressFn("S4", 0, len(pages), "编译 Wiki")
	for i, p := range pages {
		if err := ctx.Err(); err != nil {
			return err
		}
		if schema, ok := b.Lib.PageTypes[p.fm.PageType]; ok {
			if err := b.compilePage(ctx, p, schema, links); err != nil {
				return fmt.Errorf("%s: %w", p.fm.Slug, err)
			}
		}
		b.opts.ProgressFn("S4", i+1, len(pages), p.fm.Slug)
	}
	return nil
}

func cardHashes(cards []model.SectionCard) ([]string, string, error) {
	hashes := make([]string, len(cards))
	for i, c := range cards {
		data, err := json.Marshal(c)
		if err != nil {
			return nil, "", err
		}
		hashes[i] = wiki.HashText(string(data))
	}
	return hashes, wiki.HashText(strings.Join(hashes, "\n")), nil
}

// Store the input fingerprints alongside the aggregate hash so patches can
// identify changed cards even if a previous compile sampled only a subset.
type pageMetadata struct {
	model.WikiFrontmatter `yaml:",inline"`
	Inputs                []string `yaml:"source_card_hashes,omitempty"`
}

func (b *build) compilePage(ctx context.Context, p pageSpec, schema model.PageTypeSchema, links []availableLink) error {
	fm := p.fm
	fm.Title = schema.TitlePrefix + fm.Title
	rel := filepath.Join(schema.Directory, fm.Slug+".md")
	if !filepath.IsLocal(rel) {
		return fmt.Errorf("invalid page path %q", rel)
	}
	old, err := readPage(b.Lib, rel)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if old != nil && old.Frontmatter.Locked {
		b.result.HumanPreserved++
		return b.syncPage(ctx, old)
	}
	p.cards = sample(p.cards, b.Lib.WikiRules.MaxCardsPerPage)
	hashes, hash, err := cardHashes(p.cards)
	if err != nil {
		return err
	}
	fm.SourceCardsHash = hash
	file := schema.PromptFile
	if file == "" {
		file = "s4_compile.md"
	}
	var existing string
	inputs := p.cards
	if old != nil && !b.opts.ForceRebuild {
		if old.Frontmatter.SourceCardsHash == fm.SourceCardsHash {
			return b.syncPage(ctx, old)
		}
		file = "s4_patch.md"
		existing = old.Body
		var previous pageMetadata
		normRaw := strings.ReplaceAll(old.RawMarkdown, "\r\n", "\n")
		if strings.HasPrefix(normRaw, "---\n") {
			if end := strings.Index(normRaw[4:], "\n---\n"); end >= 0 {
				if err = yaml.Unmarshal([]byte(normRaw[4:4+end]), &previous); err != nil {
					return err
				}
			}
		}
		known := map[string]bool{}
		for _, h := range previous.Inputs {
			known[h] = true
		}
		inputs = nil
		for i, h := range hashes {
			if !known[h] {
				inputs = append(inputs, p.cards[i])
			}
		}
		if len(inputs) == 0 {
			inputs = p.cards
		}
	}
	payload, err := json.Marshal(map[string]any{
		"title": fm.Title, "slug": fm.Slug, "page_type": fm.PageType,
		"description": schema.Description, "sections": schema.Sections,
		"existing_body": existing, "cards": inputs, "available_links": links,
		"language": b.Lib.Config.Library.OutputLanguage,
	})
	if err != nil {
		return err
	}
	body, err := b.chat(ctx, file, "输出完整 Markdown 正文，按 sections 使用 ## 标题。区分原文明示、跨书归纳、库中空白。仅使用所给证据的真实 ID，不要生成脚注定义。原文引用只写 `{{quote:a_xxxx}}`（不要在后面再加 `[^a_xxxx]`）；概括性论断只写 `[^a_xxxx]`。不要同一处写两次相同锚点。请在正文中自然地用 [[slug|标题]] 链接相关概念、主题和来源，只能使用 available_links 中的其他页面。", string(payload), nil)
	if err != nil {
		return err
	}
	if strings.TrimSpace(body) == "" {
		return errors.New("empty wiki completion")
	}
	// A model request can take minutes. Re-read ownership and locks before merging.
	latest, err := readPage(b.Lib, rel)
	if err != nil && !(old == nil && errors.Is(err, os.ErrNotExist)) {
		return err
	}
	return b.savePage(ctx, rel, latest, fm, body, hashes)
}

func (e *Engine) activeAnchor(ctx context.Context, id string) (*model.Anchor, error) {
	a, err := e.Meta.GetAnchor(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("citation %s: %w", id, err)
	}
	if a == nil || a.Status != model.AnchorActive {
		return nil, fmt.Errorf("inactive citation %s", id)
	}
	return a, nil
}

func (e *Engine) syncPage(ctx context.Context, page *model.WikiPage) error {
	var links []model.Link
	for _, slug := range wiki.ExtractWikiLinks(page.Body) {
		links = append(links, model.Link{SourceSlug: page.Slug, TargetSlug: slug, Kind: "wikilink", Weight: 1})
	}
	var backlinks []model.Backlink
	for _, id := range wiki.ExtractAnchorIDs(page.Body) {
		a, err := e.activeAnchor(ctx, id)
		if err != nil {
			return err
		}
		backlinks = append(backlinks, model.Backlink{AnchorID: id, BlockID: a.BlockID, BookID: a.BookID, WikiSlug: page.Slug, WikiTitle: page.Frontmatter.Title})
	}
	return e.Meta.ReplaceWikiLinks(ctx, page.Slug, links, backlinks)
}

var reAnyAnchorTag = regexp.MustCompile(`\{\{quote:(a_[\w-]+)\}\}|\[\^(a_[\w-]+)\]`)

func (e *Engine) sanitizeAnchors(ctx context.Context, md string) string {
	return reAnyAnchorTag.ReplaceAllStringFunc(md, func(tok string) string {
		m := reAnyAnchorTag.FindStringSubmatch(tok)
		id := m[1]
		if id == "" {
			id = m[2]
		}
		if _, err := e.activeAnchor(ctx, id); err != nil {
			return ""
		}
		return tok
	})
}

func (b *build) savePage(ctx context.Context, rel string, old *model.WikiPage, fm model.WikiFrontmatter, body string, inputs []string) error {
	if old != nil && old.Frontmatter.Locked {
		b.result.HumanPreserved++
		return b.syncPage(ctx, old)
	}
	body = b.sanitizeAnchors(ctx, body)
	lookup := func(id string) (*model.Anchor, *model.Book, error) {
		a, err := b.activeAnchor(ctx, id)
		if err != nil {
			return nil, nil, err
		}
		book, err := b.Meta.GetBook(ctx, a.BookID)
		return a, book, err
	}
	filled, _, err := anchor.BackfillMarkdown(body, lookup)
	if err != nil {
		return err
	}
	if old != nil {
		// A user-added heading has no machine baseline, even if the model copied it.
		_, secs := wiki.SplitSections(old.Body)
		for _, s := range secs {
			if old.Frontmatter.SectionHashes[s.Heading] == "" {
				old.Frontmatter.SectionHashes[s.Heading] = "human"
			}
		}
	}
	merged, human := wiki.MergePreservingHumanSections(old, filled)
	if len(human) > 0 {
		// A preserved section may restore references or displace the final footnotes.
		merged, _, err = anchor.BackfillMarkdown(merged, lookup)
		if err != nil {
			return err
		}
	}
	fm.UpdatedAt = time.Now().UTC()
	raw, err := wiki.RenderPage(fm, merged)
	if err != nil {
		return err
	}
	page, err := wiki.ParsePage(rel, raw)
	if err != nil {
		return err
	}
	// RenderPage recalculates all hashes. Retain the last machine baseline for
	// human-owned sections so ownership survives subsequent rebuilds.
	for _, h := range human {
		page.Frontmatter.SectionHashes[h] = old.Frontmatter.SectionHashes[h]
	}
	header, err := yaml.Marshal(pageMetadata{page.Frontmatter, inputs})
	if err != nil {
		return err
	}
	raw = "---\n" + string(header) + "---\n\n" + page.Body
	if err = writeAtomic(filepath.Join(b.Lib.WikiDir(), rel), []byte(raw)); err != nil {
		return err
	}
	b.result.PagesWritten++
	if err := wiki.AppendLog(b.Lib.WikiDir(), "build", "写入 "+rel); err != nil {
		return err
	}
	b.result.HumanPreserved += len(human)
	return b.syncPage(ctx, page)
}
