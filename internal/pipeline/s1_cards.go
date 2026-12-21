package pipeline

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Lan-zk/ardea/internal/anchor"
	"github.com/Lan-zk/ardea/internal/llm"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/storage"
	"github.com/Lan-zk/ardea/internal/wiki"
)

const cardFormat = `JSON: {
 "summary":"...",
 "mentions":[{"surface":"...","kind":"concept|entity|work|term"}],
 "claims":[{"proposition":"...","proposer":"...","author_stance":"endorse|report|refute|ironic|uncertain",
 "modality":"certain|probable|hypothetical","evidence_quote":"..."}]
}`

var s1CardSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"summary": map[string]any{"type": "string"},
		"mentions": map[string]any{
			"type": "array",
			"items": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"surface": map[string]any{"type": "string"},
					"kind":    map[string]any{"type": "string", "enum": []string{"concept", "entity", "work", "term"}},
				},
				"required": []string{"surface", "kind"},
			},
		},
		"claims": map[string]any{
			"type": "array",
			"items": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"proposition":    map[string]any{"type": "string"},
					"proposer":       map[string]any{"type": "string"},
					"author_stance":  map[string]any{"type": "string", "enum": []string{"endorse", "report", "refute", "ironic", "uncertain"}},
					"modality":       map[string]any{"type": "string", "enum": []string{"certain", "probable", "hypothetical"}},
					"evidence_quote": map[string]any{"type": "string"},
				},
				"required": []string{"proposition", "proposer", "author_stance", "modality", "evidence_quote"},
			},
		},
	},
	"required": []string{"summary", "mentions", "claims"},
}

type sectionTask struct {
	doc          *model.CanonicalDocument
	sec          model.Section
	text         string
	cards        map[string]model.SectionCard
	existingCard model.SectionCard
	done         bool
	embedOnly    bool
}

func (t sectionTask) key() string { return t.doc.Revision.RevisionID + ":" + t.sec.SectionID }

// bookProfile resolves the effective extraction profile for a book.
func bookProfile(book model.Book) string {
	if p := model.NormalizeProfile(book.Profile); p != "" {
		return p
	}
	if g := strings.TrimSpace(book.Genre); model.IsKnownProfile(g) {
		return model.NormalizeProfile(g)
	}
	return ""
}

func bookGenreLabel(book model.Book) string {
	if p := strings.TrimSpace(book.Profile); p != "" {
		return p
	}
	return strings.TrimSpace(book.Genre)
}

// s1PromptFile selects a profile-specific S1 prompt when it exists, falling back to s1_card.md.
func s1PromptFile(prompts map[string]string, profile string) string {
	if p := model.NormalizeProfile(profile); model.IsKnownProfile(p) {
		if file := "s1_card_" + p + ".md"; strings.TrimSpace(prompts[file]) != "" {
			return file
		}
	}
	return "s1_card.md"
}

func (t sectionTask) input() string {
	parts := []string{t.doc.Book.Title}
	if tags := model.NormalizeTags(t.doc.Book.Tags); len(tags) > 0 {
		parts = append(parts, "分类: "+strings.Join(tags, ", "))
	}
	if genre := bookGenreLabel(t.doc.Book); genre != "" {
		parts = append(parts, "体裁: "+genre)
	}
	if len(t.sec.HeadingPath) > 0 {
		parts = append(parts, strings.Join(t.sec.HeadingPath, " / "))
	}
	return fmt.Sprintf("[%s]\n%s", strings.Join(parts, " | "), t.text)
}

// SuggestBookClassification derives grounded tag suggestions and a profile
// heuristic from cards and document structure without any LLM calls. It never
// writes to doc or cards; callers decide whether to apply the suggestions.
func SuggestBookClassification(doc *model.CanonicalDocument, cards []model.SectionCard) (tags []string, profile string) {
	if doc == nil {
		return nil, ""
	}
	var grounded strings.Builder
	for _, blk := range doc.Blocks {
		grounded.WriteString(fold(blk.RawText))
	}
	for _, fn := range doc.Footnotes {
		grounded.WriteString(fold(fn.RawText))
	}
	haystack := grounded.String()
	counts := map[string]int{}
	for _, card := range cards {
		seen := map[string]bool{}
		for _, m := range card.Mentions {
			s := strings.TrimSpace(m.Surface)
			if s == "" || seen[s] || isNoisyConceptSurface(s) {
				continue
			}
			if haystack != "" && !strings.Contains(haystack, fold(s)) {
				continue
			}
			seen[s] = true
			counts[s]++
		}
	}
	ordered := slices.Sorted(maps.Keys(counts))
	slices.SortStableFunc(ordered, func(a, b string) int {
		if counts[a] != counts[b] {
			return counts[b] - counts[a]
		}
		return strings.Compare(a, b)
	})
	for _, s := range ordered {
		if counts[s] >= 2 {
			tags = append(tags, s)
			if len(tags) >= 5 {
				break
			}
		}
	}
	if len(tags) == 0 {
		for _, s := range ordered {
			tags = append(tags, s)
			if len(tags) >= 3 {
				break
			}
		}
	}
	return model.NormalizeTags(tags), suggestBookProfile(doc)
}

func suggestBookProfile(doc *model.CanonicalDocument) string {
	genre := strings.ToLower(strings.TrimSpace(doc.Book.Genre + " " + doc.Book.Profile))
	scores := map[string]int{}
	hasGenre := func(words ...string) bool {
		for _, w := range words {
			if strings.Contains(genre, w) {
				return true
			}
		}
		return false
	}
	var text strings.Builder
	entryBlocks, totalBlocks := 0, 0
	for _, blk := range doc.Blocks {
		if blk.Kind == model.BlockHeading {
			continue
		}
		totalBlocks++
		if blk.Kind == model.BlockEntry {
			entryBlocks++
		}
		if text.Len() < 200000 {
			text.WriteString(blk.RawText)
			text.WriteByte('\n')
		}
	}
	lower := strings.ToLower(text.String())
	countHits := func(keywords []string) int {
		hits := 0
		for _, kw := range keywords {
			if strings.Contains(lower, kw) {
				hits++
			}
		}
		return hits
	}
	if hasGenre("fiction", "novel", "小说", "诗", "戏剧", "drama", "poetry", "童话", "故事", "narrative") {
		scores[model.ProfileFiction] += 3
	}
	dialogue := strings.Count(text.String(), "“") + strings.Count(text.String(), "「") + strings.Count(text.String(), `"`)
	sentences := strings.Count(text.String(), "。") + strings.Count(text.String(), ".") + 1
	if dialogue >= 4 && dialogue*4 >= sentences {
		scores[model.ProfileFiction] += 2
	}
	if countHits([]string{"他说", "她说", "说道", "心想", "仿佛", "忽然", "那一刻", "whispered", "said"}) >= 3 {
		scores[model.ProfileFiction] += 2
	}
	if hasGenre("academic", "paper", "论文", "学术", "研究", "thesis", "journal") {
		scores[model.ProfileAcademic] += 3
	}
	if hits := countHits([]string{"研究方法", "实证", "假设", "文献综述", "样本", "实验", "显著", "理论框架", "方法论", "methodology", "hypothesis", "empirical", "experiment", "dataset", "sample size", "literature review"}); hits >= 4 {
		scores[model.ProfileAcademic] += 2
	} else if hits >= 2 {
		scores[model.ProfileAcademic]++
	}
	if len(doc.Footnotes) >= 3 && len(doc.Footnotes)*4 >= max(1, totalBlocks) {
		scores[model.ProfileAcademic] += 2
	}
	if hasGenre("reference", "manual", "handbook", "工具书", "词典", "手册", "规范", "标准", "指南") {
		scores[model.ProfileReference] += 3
	}
	if totalBlocks >= 4 && entryBlocks*4 >= totalBlocks {
		scores[model.ProfileReference] += 2
	}
	if hits := countHits([]string{"定义", "术语", "参数", "约束", "接口", "返回值", "默认值", "配置项", "规范", "definition", "parameter", "constraint", "interface", "default", "usage"}); hits >= 4 {
		scores[model.ProfileReference] += 2
	} else if hits >= 2 {
		scores[model.ProfileReference]++
	}
	if hasGenre("primary", "经典", "原典", "经卷", "古籍", "原始文献", "经文", "scripture", "classic") {
		scores[model.ProfilePrimarySource] += 3
	}
	best, bestScore := model.ProfileNonfiction, 0
	for _, p := range []string{model.ProfileFiction, model.ProfileAcademic, model.ProfileReference, model.ProfilePrimarySource} {
		if scores[p] > bestScore {
			best, bestScore = p, scores[p]
		}
	}
	return best
}

func loadCards(path string) ([]model.SectionCard, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	dec := json.NewDecoder(f)
	var cards []model.SectionCard
	for {
		var c model.SectionCard
		err = dec.Decode(&c)
		if err == io.EOF {
			return cards, nil
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		cards = append(cards, c)
	}
}

func (e *Engine) readCards(ctx context.Context) ([]model.SectionCard, error) {
	books, err := e.Meta.ListBooks(ctx)
	if err != nil {
		return nil, err
	}
	active := map[string]string{}
	for _, book := range books {
		active[book.BookID] = book.ActiveRevID
	}
	dir := filepath.Dir(e.Lib.CardsPath(""))
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var all []model.SectionCard
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".jsonl" {
			continue
		}
		cards, err := loadCards(filepath.Join(dir, entry.Name()))
		if err != nil {
			return nil, err
		}
		for _, c := range cards {
			if active[c.BookID] == c.RevisionID {
				all = append(all, c)
			}
		}
	}
	return all, nil
}

func selected(sections []model.Section, mode string) []model.Section {
	if mode != "preview" {
		return sections
	}
	var body []model.Section
	for _, sec := range sections {
		if sec.RuneCount >= 200 {
			body = append(body, sec)
		}
	}
	if len(body) > 0 {
		sections = body
	}
	if len(sections) <= 5 {
		return sections
	}
	var out []model.Section
	for i := 0; i < 5; i++ {
		out = append(out, sections[i*(len(sections)-1)/4])
	}
	return out
}

func (b *build) plan(ctx context.Context, docs []*model.CanonicalDocument) ([]sectionTask, error) {
	done, err := b.Meta.ListDoneJobItems(ctx, "build_s1_"+b.opts.Mode)
	if err != nil {
		return nil, err
	}
	var tasks []sectionTask
	for _, doc := range docs {
		existing, err := loadCards(b.Lib.CardsPath(doc.Book.BookID))
		if err != nil {
			return nil, err
		}
		cards := map[string]model.SectionCard{}
		for _, c := range existing {
			if c.RevisionID == doc.Revision.RevisionID {
				cards[c.SectionID] = c
			}
		}
		texts := map[string][]string{}
		for _, block := range doc.Blocks {
			texts[block.SectionID] = append(texts[block.SectionID], block.RawText)
		}
		for _, fn := range doc.Footnotes {
			texts[fn.SectionID] = append(texts[fn.SectionID], "注："+fn.RawText)
		}
		promptFile := s1PromptFile(b.Lib.Prompts, bookProfile(doc.Book))
		promptHash := wiki.HashText(b.Lib.Prompts[promptFile] + cardFormat)
		fastModel := b.Lib.Config.LLM.FastModel
		for _, sec := range selected(doc.Sections, b.opts.Mode) {
			t := sectionTask{doc: doc, sec: sec, text: strings.Join(texts[sec.SectionID], "\n"), cards: cards}
			existingCard, exists := cards[sec.SectionID]
			nonEmpty := existingCard.Summary != "" || len(existingCard.Claims) > 0
			modelMatch := existingCard.Model == "" || fastModel == "" || existingCard.Model == fastModel
			promptMatch := existingCard.PromptHash == "" || existingCard.PromptHash == promptHash
			t.done = done[t.key()] && exists && nonEmpty && modelMatch && promptMatch
			if t.done && b.Vector != nil && !b.Vector.Has(sec.SectionID) && !model.IsNonContentSection(sec.HeadingPath, sec.Title, len(existingCard.Claims)) {
				t.done = false
				t.embedOnly = true
				t.existingCard = existingCard
			}
			tasks = append(tasks, t)
		}
	}
	return tasks, nil
}

func (b *build) extract(ctx context.Context, tasks []sectionTask) (err error) {
	now := time.Now().UTC()
	job := model.Job{JobID: "build_s1_" + b.opts.Mode, Kind: "build", Mode: b.opts.Mode, Status: model.JobRunning, BudgetUSD: b.opts.BudgetUSD, TotalItems: len(tasks), CreatedAt: now, UpdatedAt: now}
	pending := make(chan sectionTask, len(tasks))
	for _, t := range tasks {
		if t.done {
			job.DoneItems++
		} else {
			pending <- t
		}
	}
	close(pending)
	if err = b.Meta.UpsertJob(ctx, &job); err != nil {
		return err
	}
	defer func() {
		job.Status = model.JobCompleted
		if err != nil {
			job.Status = model.JobFailed
			job.ErrorMsg = err.Error()
			if ctx.Err() != nil {
				job.Status = model.JobCanceled
			}
		}
		job.UpdatedAt = time.Now().UTC()
		job.SpentUSD = b.spent()
		err = errors.Join(err, b.Meta.UpsertJob(context.WithoutCancel(ctx), &job))
	}()
	b.opts.ProgressFn("S1", job.DoneItems, len(tasks), "抽取节卡片")
	work, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	var wg sync.WaitGroup
	var mu sync.Mutex
	vectorsUpdated := 0
	if b.Vector != nil && b.Provider != nil && b.Vector.Len() > 0 {
		meta, idErr := resolveVectorSpaceFromProvider(ctx, b.Provider)
		if idErr != nil {
			return idErr
		}
		if meta.Model != "" {
			if err := storage.VerifyVectorSpace(b.Vector, meta); err != nil {
				return err
			}
		}
	}
	// Serialize the file replacement and checkpoint. A crash before MarkJobItem
	// replays the section by ID, without appending a duplicate card.
	commit := func(t sectionTask, c model.SectionCard, anchors []model.Anchor, v []float32) error {
		mu.Lock()
		defer mu.Unlock()
		if err := work.Err(); err != nil {
			return err
		}
		if err := b.Meta.SaveAnchors(work, anchors); err != nil {
			return err
		}
		// Snapshot the upserted rows under the same lock as the card checkpoint.
		records, err := b.Meta.ListAnchorsByBook(work, c.BookID)
		if err != nil {
			return err
		}
		var buf bytes.Buffer
		encoder := json.NewEncoder(&buf)
		for _, a := range records {
			if err := encoder.Encode(a); err != nil {
				return err
			}
		}
		if err := writeAtomic(filepath.Join(b.Lib.Root, "build", "anchors", c.BookID+".jsonl"), buf.Bytes()); err != nil {
			return err
		}
		meta := map[string]string{"book_id": c.BookID, "book_title": t.doc.Book.Title, "section_id": c.SectionID, "snippet": c.Summary, "page_label": t.sec.PageStart}
		if blkID := firstBodyBlockID(t.doc, c.SectionID); blkID != "" {
			meta["block_id"] = blkID
		} else if len(t.sec.BlockIDs) > 0 {
			meta["block_id"] = t.sec.BlockIDs[0]
		}
		if !model.IsNonContentSection(t.sec.HeadingPath, t.sec.Title, len(c.Claims)) && b.Vector != nil {
			if prov, idErr := resolveVectorSpaceFromProvider(work, b.Provider); idErr != nil {
				return idErr
			} else if prov.Model != "" {
				prov.Dim = len(v)
				if b.Vector.Len() == 0 {
					if err := b.Vector.SetProvenance(prov); err != nil {
						return err
					}
				} else if err := storage.VerifyVectorSpace(b.Vector, prov); err != nil {
					return err
				}
			}
			if err := b.Vector.Upsert(c.SectionID, v, meta); err != nil {
				return err
			}
		}
		if b.Vector != nil && (b.result.CardsCreated+1)%25 == 0 {
			if err := b.Vector.Save(); err != nil {
				return err
			}
		}
		t.cards[c.SectionID] = c
		var data bytes.Buffer
		enc := json.NewEncoder(&data)
		for _, sec := range t.doc.Sections {
			if card, ok := t.cards[sec.SectionID]; ok {
				if err := enc.Encode(card); err != nil {
					return err
				}
			}
		}
		if err := writeAtomic(b.Lib.CardsPath(c.BookID), data.Bytes()); err != nil {
			return err
		}
		if err := b.Meta.MarkJobItem(work, model.JobItem{JobID: job.JobID, ItemKey: t.key(), Status: model.JobCompleted, UpdatedAt: time.Now().UTC()}); err != nil {
			return err
		}
		b.result.CardsCreated++
		job.DoneItems++
		b.opts.ProgressFn("S1", job.DoneItems, len(tasks), c.SectionID)
		return nil
	}
	for range min(b.opts.Concurrency, len(pending)) {
		wg.Go(func() {
			for t := range pending {
				if work.Err() != nil {
					return
				}
				if t.embedOnly {
					existingCard := t.existingCard
					embedInput := model.BuildSectionEmbedInput(t.doc.Book.Title, t.sec.HeadingPath, existingCard.Summary, existingCard.Claims, t.text)
					vecs, err := b.embed(work, []string{embedInput})
					if err == nil {
						meta := map[string]string{"book_id": existingCard.BookID, "book_title": t.doc.Book.Title, "section_id": existingCard.SectionID, "snippet": existingCard.Summary, "page_label": t.sec.PageStart}
						if blkID := firstBodyBlockID(t.doc, existingCard.SectionID); blkID != "" {
							meta["block_id"] = blkID
						} else if len(t.sec.BlockIDs) > 0 {
							meta["block_id"] = t.sec.BlockIDs[0]
						}
						mu.Lock()
						if err = work.Err(); err == nil {
							if prov, idErr := resolveVectorSpaceFromProvider(work, b.Provider); idErr != nil {
								err = idErr
							} else if prov.Model != "" {
								prov.Dim = len(vecs[0])
								if b.Vector.Len() == 0 {
									err = b.Vector.SetProvenance(prov)
								} else {
									err = storage.VerifyVectorSpace(b.Vector, prov)
								}
							}
							if err == nil {
								err = b.Vector.Upsert(existingCard.SectionID, vecs[0], meta)
							}
							if err == nil {
								err = b.Meta.MarkJobItem(work, model.JobItem{JobID: job.JobID, ItemKey: t.key(), Status: model.JobCompleted, UpdatedAt: time.Now().UTC()})
							}
							if err == nil {
								vectorsUpdated++
								job.DoneItems++
								b.opts.ProgressFn("S1", job.DoneItems, len(tasks), existingCard.SectionID+" (embed)")
							}
						}
						mu.Unlock()
					}
					if err != nil {
						cancel(fmt.Errorf("%s: %w", t.key(), err))
						return
					}
					continue
				}
				card, anchors, v, err := b.extractOne(work, t)
				if err == nil {
					err = commit(t, card, anchors, v)
				}
				if err != nil {
					cancel(fmt.Errorf("%s: %w", t.key(), err))
					return
				}
			}
		})
	}
	wg.Wait()
	setProv := func() error {
		if b.Vector != nil && b.Provider != nil && b.Vector.Len() > 0 {
			meta, idErr := resolveVectorSpaceFromProvider(context.WithoutCancel(ctx), b.Provider)
			if idErr != nil {
				return idErr
			}
			if meta.Model != "" {
				return b.Vector.SetProvenance(meta)
			}
		}
		return nil
	}
	if cause := context.Cause(work); cause != nil {
		if b.result.CardsCreated > 0 || vectorsUpdated > 0 {
			_ = setProv()
			_ = b.Vector.Save()
		}
		return cause
	}
	if b.result.CardsCreated > 0 || vectorsUpdated > 0 {
		if err := setProv(); err != nil {
			return err
		}
		if err := b.Vector.Save(); err != nil {
			return err
		}
	}
	return nil
}

func resolveVectorSpaceFromProvider(ctx context.Context, p llm.ModelProvider) (storage.VectorSpaceMeta, error) {
	if p == nil {
		return storage.VectorSpaceMeta{}, nil
	}
	if rid, ok := p.(interface {
		ResolveEmbedIdentity(context.Context) (string, string, string, error)
	}); ok {
		prov, baseURL, mdl, err := rid.ResolveEmbedIdentity(ctx)
		if err != nil {
			return storage.VectorSpaceMeta{}, err
		}
		return storage.VectorSpaceMeta{
			Provider:     prov,
			BaseURL:      baseURL,
			Model:        mdl,
			InputVersion: model.EmbedInputVersion,
		}, nil
	}
	return vectorSpaceFromProvider(p), nil
}

func vectorSpaceFromProvider(p llm.ModelProvider) storage.VectorSpaceMeta {
	if p == nil {
		return storage.VectorSpaceMeta{}
	}
	if id, ok := p.(interface{ EmbedIdentity() (string, string, string) }); ok {
		prov, baseURL, mdl := id.EmbedIdentity()
		return storage.VectorSpaceMeta{
			Provider:     prov,
			BaseURL:      baseURL,
			Model:        mdl,
			InputVersion: model.EmbedInputVersion,
		}
	}
	return storage.VectorSpaceMeta{}
}

func (b *build) extractOne(ctx context.Context, t sectionTask) (model.SectionCard, []model.Anchor, []float32, error) {
	promptFile := s1PromptFile(b.Lib.Prompts, bookProfile(t.doc.Book))
	c := model.SectionCard{
		CardID: shortID("card", t.key()), BookID: t.doc.Book.BookID,
		RevisionID: t.doc.Revision.RevisionID, SectionID: t.sec.SectionID,
		HeadingPath: t.sec.HeadingPath, Model: b.Lib.Config.LLM.FastModel,
		PromptHash: wiki.HashText(b.Lib.Prompts[promptFile] + cardFormat),
		CreatedAt:  time.Now().UTC(),
	}
	var anchors []model.Anchor
	input := t.input()
	for attempt := 0; attempt < 2; attempt++ {
		var response model.SectionCard
		if _, err := b.chatWithSchema(ctx, promptFile, cardFormat, input, s1CardSchema, &response); err != nil {
			return c, nil, nil, err
		}
		if attempt == 0 {
			c.Summary = response.Summary
			c.Mentions = response.Mentions
		}
		var rejected []model.Claim
		allowedStances := b.Lib.WikiRules.StanceValues
		for _, claim := range response.Claims {
			a, err := anchor.MintAnchor(t.doc, t.sec.SectionID, claim.EvidenceQuote)
			stanceOK := model.ValidAuthorStance(claim.AuthorStance)
			if stanceOK && len(allowedStances) > 0 {
				stanceOK = slices.Contains(allowedStances, string(claim.AuthorStance))
			}
			if err != nil || !stanceOK || strings.TrimSpace(claim.Proposition) == "" {
				rejected = append(rejected, claim)
				continue
			}
			claim.AnchorID = a.AnchorID
			claim.VerificationStatus = model.ClaimVerified
			if !slices.Contains(c.Claims, claim) {
				c.Claims = append(c.Claims, claim)
				anchors = append(anchors, *a)
			}
		}
		if len(rejected) == 0 {
			break
		}
		bad, _ := json.Marshal(rejected)
		input += "\n仅修正以下无效 claims，使用本节逐字原文和合法 author_stance，无法核实则删除。\n" + string(bad)
	}
	embedInput := model.BuildSectionEmbedInput(t.doc.Book.Title, t.sec.HeadingPath, c.Summary, c.Claims, t.text)
	vectors, err := b.embed(ctx, []string{embedInput})
	if err != nil {
		return c, nil, nil, err
	}
	return c, anchors, vectors[0], nil
}

func firstBodyBlockID(doc *model.CanonicalDocument, sectionID string) string {
	for _, blk := range doc.Blocks {
		if blk.SectionID == sectionID && blk.Kind != model.BlockHeading {
			return blk.BlockID
		}
	}
	return ""
}
