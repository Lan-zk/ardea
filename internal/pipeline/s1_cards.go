package pipeline

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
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
	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/llm"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/storage"
	"github.com/Lan-zk/ardea/internal/storage/embeddings"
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
	if zone := strings.TrimSpace(t.sec.Zone); zone != "" && zone != "body" {
		parts = append(parts, "区域: "+zone)
	}
	if contrib := strings.TrimSpace(t.sec.Contributor); contrib != "" {
		if t.sec.ContributorRole != "" {
			parts = append(parts, fmt.Sprintf("责任主体: %s (%s)", contrib, t.sec.ContributorRole))
		} else {
			parts = append(parts, "责任主体: "+contrib)
		}
	} else if t.sec.ContributorRole != "" {
		parts = append(parts, "责任角色: "+t.sec.ContributorRole)
	} else if author := strings.TrimSpace(t.doc.Book.Author); author != "" {
		parts = append(parts, "作者: "+author)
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
	return model.NormalizeTags(tags), library.SuggestBookProfile(doc)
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

func isNonContentSection(sec model.Section) bool {
	return sec.Zone == "bibliography" || sec.Zone == "index" || model.IsNonContentSection(sec.HeadingPath, sec.Title, 0)
}

// selected chooses the sections processed for the given build mode. Both
// "preview" and "inspect" are inspection modes: non-content sections are
// removed before representative selection so bibliography/index/front matter
// entries never steal one of the five representative slots.
func selected(sections []model.Section, mode string) []model.Section {
	if mode != "preview" && mode != "inspect" {
		return sections
	}
	content := make([]model.Section, 0, len(sections))
	for _, sec := range sections {
		if isNonContentSection(sec) {
			continue
		}
		content = append(content, sec)
	}
	sections = content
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
	var tasks []sectionTask
	for _, doc := range docs {
		if doc.Book.IndexOnly {
			continue
		}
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
		// Reindex rebuilds anchors but discards job history. Validate the persisted evidence directly.
		active := map[string]bool{}
		knownRevAnchor := map[string]bool{}
		if len(cards) > 0 {
			anchors, err := b.Meta.ListAnchorsByBook(ctx, doc.Book.BookID)
			if err != nil {
				return nil, err
			}
			for _, a := range anchors {
				if a.Status == model.AnchorActive {
					active[a.AnchorID] = true
				}
				if a.RevisionID == doc.Revision.RevisionID {
					knownRevAnchor[a.AnchorID] = true
				}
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
			if sec.Zone == "bibliography" || sec.Zone == "index" || model.IsNonContentSection(sec.HeadingPath, sec.Title, 0) {
				continue
			}
			t := sectionTask{doc: doc, sec: sec, text: strings.Join(texts[sec.SectionID], "\n"), cards: cards}
			existingCard, exists := cards[sec.SectionID]
			nonEmpty := existingCard.Summary != "" || len(existingCard.Claims) > 0
			modelMatch := existingCard.Model == "" || fastModel == "" || existingCard.Model == fastModel
			promptMatch := existingCard.PromptHash == "" || existingCard.PromptHash == promptHash
			t.done = exists && nonEmpty && modelMatch && promptMatch
			if t.done {
				for _, cl := range existingCard.Claims {
					if cl.AnchorID == "" {
						t.done = false
						break
					}
					if cl.VerificationStatus == model.ClaimNeedsHumanReview {
						if !knownRevAnchor[cl.AnchorID] {
							t.done = false
							break
						}
						continue
					}
					if !active[cl.AnchorID] {
						t.done = false
						break
					}
				}
			}
			if t.done && b.Vector != nil && !b.Vector.Has(sec.SectionID) && !model.IsNonContentSection(sec.HeadingPath, sec.Title, len(existingCard.Claims)) {
				t.done = false
				t.embedOnly = true
				t.existingCard = existingCard
			}
			if t.done && b.Meta != nil {
				if err := b.Meta.UpsertCard(ctx, existingCard, t.sec.Contributor); err != nil {
					return nil, err
				}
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
	staged := map[string]stagedS1Vector{}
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
		if err := b.Meta.UpsertCard(work, c, t.sec.Contributor); err != nil {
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
			prov, idErr := resolveVectorSpaceFromProvider(work, b.Provider)
			if idErr != nil {
				return idErr
			}
			if prov.Model != "" && b.Vector.Len() > 0 {
				if err := storage.VerifyVectorSpace(b.Vector, prov); err != nil {
					return err
				}
			}
			staged[c.BookID+"\x00"+c.SectionID] = stagedS1Vector{
				doc: t.doc, sectionID: c.SectionID, vec: slices.Clone(v), meta: meta,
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
							} else if prov.Model != "" && b.Vector.Len() > 0 {
								err = storage.VerifyVectorSpace(b.Vector, prov)
							}
							if err == nil {
								staged[existingCard.BookID+"\x00"+existingCard.SectionID] = stagedS1Vector{
									doc: t.doc, sectionID: existingCard.SectionID, vec: slices.Clone(vecs[0]), meta: meta,
								}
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
	flush := func() error {
		if b.Vector == nil || len(staged) == 0 {
			return nil
		}
		return b.flushS1Vectors(context.WithoutCancel(ctx), staged)
	}
	if cause := context.Cause(work); cause != nil {
		if len(staged) > 0 {
			_ = flush()
		}
		return cause
	}
	return flush()
}

type stagedS1Vector struct {
	doc       *model.CanonicalDocument
	sectionID string
	vec       []float32
	meta      map[string]string
}

// flushS1Vectors persists all vectors accumulated during an extract in one
// batch commit point: one optional BatchUpsert, one shard per book with
// expected.json update, and one Vector.Save(). The previous implementation
// called Vector.Save() every 25 cards, which was both slow and non-atomic.
func (b *build) flushS1Vectors(ctx context.Context, staged map[string]stagedS1Vector) error {
	keys := slices.Sorted(maps.Keys(staged))
	prov := vectorSpaceFromProvider(b.Provider)
	if prov.Model == "" && b.Provider != nil {
		resolved, err := resolveVectorSpaceFromProvider(ctx, b.Provider)
		if err != nil {
			return err
		}
		prov = resolved
	}
	firstVec := staged[keys[0]].vec
	if prov.Model != "" {
		prov.Dim = len(firstVec)
		if b.Vector.Len() == 0 {
			if err := b.Vector.SetProvenance(prov); err != nil {
				return err
			}
		} else if err := storage.VerifyVectorSpace(b.Vector, prov); err != nil {
			return err
		}
	}
	items := make([]storage.BatchItem, 0, len(keys))
	for _, k := range keys {
		s := staged[k]
		items = append(items, storage.BatchItem{ID: s.sectionID, Vec: s.vec, Meta: s.meta})
	}
	if batcher, ok := b.Vector.(interface {
		BatchUpsert([]storage.BatchItem) error
	}); ok {
		if err := batcher.BatchUpsert(items); err != nil {
			return err
		}
	} else {
		for _, item := range items {
			if err := b.Vector.Upsert(item.ID, item.Vec, item.Meta); err != nil {
				return err
			}
		}
	}
	// Publish immutable vector shards and update expected.json before Save so
	// checkpointing stores can supersede the entries with their own generation
	// without losing the atomic shard commit.
	if err := b.publishS1Shards(staged, prov); err != nil {
		return err
	}
	return b.Vector.Save()
}

func s1Digest(v any) string {
	data, _ := json.Marshal(v)
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func s1ConfigHash(lib *library.Library) string {
	cfg := lib.Config.Embedding
	if cfg.BaseURL == "" {
		cfg.BaseURL = lib.Config.LLM.BaseURL
	}
	return s1Digest([]any{cfg.Provider, strings.TrimRight(cfg.BaseURL, "/"), cfg.FallbackBaseURLs, cfg.Model, cfg.Dimension, cfg.MaxInputRunes, model.EmbedInputVersion})
}

func s1RealVectorSpace(m storage.VectorSpaceMeta) bool {
	if m.Provider == "" || m.Model == "" || m.Provider == "local" || strings.HasPrefix(m.BaseURL, "local://") {
		return false
	}
	return true
}

// publishS1Shards materializes the section vector batch as immutable shards
// under build/embeddings/<book>/<rev>/section/<space>/ and atomically updates
// build/embeddings/expected.json. It mirrors the exact row ordering and
// hashing used by service.sectionInputs so reindex/replay can reuse the shard.
func (b *build) publishS1Shards(staged map[string]stagedS1Vector, space storage.VectorSpaceMeta) error {
	if b.Vector == nil || b.Provider == nil || !s1RealVectorSpace(space) {
		return nil
	}
	root := filepath.Join(b.Lib.Root, "build", "embeddings")
	exp, err := embeddings.ReadExpected(root)
	if errors.Is(err, os.ErrNotExist) {
		exp = embeddings.Expected{Entries: map[string]embeddings.ExpectedShardEntry{}}
	} else if err != nil {
		return fmt.Errorf("read embeddings expected manifest: %w", err)
	}
	if exp.Entries == nil {
		exp.Entries = map[string]embeddings.ExpectedShardEntry{}
	}
	if exp.Generation == "" {
		exp.Generation = rand.Text()
	}
	byBook := map[string]*model.CanonicalDocument{}
	for _, k := range slices.Sorted(maps.Keys(staged)) {
		s := staged[k]
		if s.doc != nil && byBook[s.doc.Book.BookID] == nil {
			byBook[s.doc.Book.BookID] = s.doc
		}
	}
	changed := false
	for _, bookID := range slices.Sorted(maps.Keys(byBook)) {
		doc := byBook[bookID]
		revID := doc.Revision.RevisionID
		rows, err := s1SectionRows(doc, b.Lib.CardsPath(bookID))
		if err != nil {
			return fmt.Errorf("s1 shard rows %s: %w", bookID, err)
		}
		if len(rows) == 0 {
			continue
		}
		vecs := make([][]float32, len(rows))
		complete := true
		existing := loadPriorShardVectors(root, exp, bookID, revID)
		for i, row := range rows {
			if s, ok := staged[bookID+"\x00"+row.RowID]; ok {
				vecs[i] = s.vec
				continue
			}
			if lookup, ok := b.Vector.(interface {
				Lookup(string) ([]float32, bool)
			}); ok {
				if vec, ok := lookup.Lookup(row.RowID); ok {
					vecs[i] = vec
					continue
				}
			}
			if prev, ok := existing[row.RowID]; ok && prev.hash == row.InputHash {
				vecs[i] = prev.vec
				continue
			}
			complete = false
			break
		}
		if !complete || len(vecs[0]) == 0 {
			return fmt.Errorf("s1 shard incomplete vectors for book %s", bookID)
		}
		sp := space
		sp.InputVersion = model.EmbedInputVersion
		if sp.Dim == 0 {
			sp.Dim = len(vecs[0])
		}
		for i, v := range vecs {
			if err := embeddings.ValidateVector(v, sp.Dim); err != nil {
				return fmt.Errorf("s1 shard invalid vector for book %s row %s: %w", bookID, rows[i].RowID, err)
			}
		}
		rows = cloneRows(rows)
		entry := embeddings.ExpectedShardEntry{
			BookID: doc.Book.BookID, RevisionID: revID, Kind: "section",
			SpaceID:    s1Digest(sp) + "-" + exp.Generation,
			Generation: exp.Generation, ExpectedCount: len(rows),
			InputHash: s1Digest(rows), ConfigHash: s1ConfigHash(b.Lib),
		}
		if old, ok := exp.Entries[entry.Key()]; ok && old.InputHash == entry.InputHash && old.ExpectedCount == entry.ExpectedCount && old.SpaceID == entry.SpaceID && old.ConfigHash == entry.ConfigHash {
			if _, _, openErr := old.Open(root); openErr == nil {
				continue
			}
		}
		for k, e := range exp.Entries {
			if e.BookID == bookID && e.RevisionID == revID && e.Kind == "section" {
				delete(exp.Entries, k)
			}
		}
		m := embeddings.Manifest{
			Generation: entry.Generation, BookID: entry.BookID, RevisionID: entry.RevisionID,
			Kind: entry.Kind, SpaceID: entry.SpaceID, SpaceMeta: sp, Dim: sp.Dim,
		}
		dir := filepath.Join(root, filepath.FromSlash(entry.Key()))
		if _, statErr := os.Stat(dir); statErr == nil {
			// Replacing a shard at the same generation path: atomically
			// staged writes need the prior directory removed first (Windows
			// rename cannot overwrite an existing directory).
			if err := os.RemoveAll(dir); err != nil {
				return err
			}
		}
		if err := embeddings.WriteShardAtomic(dir, m, rows, vecs); err != nil {
			return err
		}
		exp.Entries[entry.Key()] = entry
		changed = true
	}
	if !changed {
		return nil
	}
	data, err := json.Marshal(exp)
	if err != nil {
		return err
	}
	return writeAtomic(filepath.Join(root, "expected.json"), data)
}

// s1SectionRows reproduces service.sectionInputs row construction for the
// cards persisted in path, in document section order.
func s1SectionRows(doc *model.CanonicalDocument, cardsPath string) ([]embeddings.Row, error) {
	cards, err := loadCards(cardsPath)
	if err != nil {
		return nil, err
	}
	byCard := map[string]model.SectionCard{}
	for _, c := range cards {
		if c.RevisionID == doc.Revision.RevisionID && c.BookID == doc.Book.BookID && c.CardID != "" {
			byCard[c.SectionID] = c
		}
	}
	byID := map[string]model.Section{}
	text := map[string][]string{}
	first := map[string]string{}
	ids := map[string][]string{}
	for _, sec := range doc.Sections {
		byID[sec.SectionID] = sec
	}
	for _, blk := range doc.Blocks {
		text[blk.SectionID] = append(text[blk.SectionID], blk.RawText)
		ids[blk.SectionID] = append(ids[blk.SectionID], blk.BlockID)
		if first[blk.SectionID] == "" && blk.Kind != model.BlockHeading {
			first[blk.SectionID] = blk.BlockID
		}
	}
	for _, fn := range doc.Footnotes {
		text[fn.SectionID] = append(text[fn.SectionID], "注："+fn.RawText)
		ids[fn.SectionID] = append(ids[fn.SectionID], fn.BlockID)
	}
	var rows []embeddings.Row
	for _, sec := range doc.Sections {
		c, ok := byCard[sec.SectionID]
		if !ok {
			continue
		}
		if len(sec.BlockIDs) == 0 || !slices.Equal(sec.BlockIDs, ids[sec.SectionID]) || len(ids[sec.SectionID]) == 0 {
			continue
		}
		if sec.Zone == "bibliography" || sec.Zone == "index" || model.IsNonContentSection(sec.HeadingPath, sec.Title, len(c.Claims)) {
			continue
		}
		input := model.BuildSectionEmbedInput(doc.Book.Title, sec.HeadingPath, c.Summary, c.Claims, strings.Join(text[sec.SectionID], "\n"))
		block := first[sec.SectionID]
		if block == "" {
			block = ids[sec.SectionID][0]
		}
		meta := map[string]string{
			"book_id": c.BookID, "book_title": doc.Book.Title, "section_id": c.SectionID,
			"snippet": c.Summary, "page_label": sec.PageStart, "block_id": block,
		}
		rows = append(rows, embeddings.Row{
			RowIndex: len(rows), RowID: c.SectionID, BookID: c.BookID, RevisionID: doc.Revision.RevisionID,
			SectionID: c.SectionID, BlockIDs: slices.Clone(ids[sec.SectionID]), RangeStart: 0,
			RangeEnd: len(ids[sec.SectionID]), InputHash: fmt.Sprintf("%x", sha256.Sum256([]byte(input))), Meta: meta,
		})
	}
	return rows, nil
}

func cloneRows(rows []embeddings.Row) []embeddings.Row {
	out := make([]embeddings.Row, len(rows))
	for i, r := range rows {
		r.BlockIDs = slices.Clone(r.BlockIDs)
		r.Meta = maps.Clone(r.Meta)
		out[i] = r
	}
	return out
}

type priorShardVector struct {
	vec  []float32
	hash string
}

func loadPriorShardVectors(root string, exp embeddings.Expected, bookID, revID string) map[string]priorShardVector {
	out := map[string]priorShardVector{}
	for _, e := range exp.Entries {
		if e.BookID != bookID || e.RevisionID != revID || e.Kind != "section" {
			continue
		}
		dir, m, err := e.Open(root)
		if err != nil {
			continue
		}
		_ = embeddings.Stream(dir, m, func(r embeddings.Row, v []float32) error {
			out[r.RowID] = priorShardVector{vec: slices.Clone(v), hash: r.InputHash}
			return nil
		})
	}
	return out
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
	if id, ok := p.(interface {
		EmbedIdentity() (string, string, string)
	}); ok {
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
		var ambiguous []model.Claim
		allowedStances := b.Lib.WikiRules.StanceValues
		for _, claim := range response.Claims {
			a, matchCount, err := anchor.MintAnchorChecked(t.doc, t.sec.SectionID, claim.EvidenceQuote)
			stanceOK := model.ValidAuthorStance(claim.AuthorStance)
			if stanceOK && len(allowedStances) > 0 {
				stanceOK = slices.Contains(allowedStances, string(claim.AuthorStance))
			}
			if err != nil || !stanceOK || strings.TrimSpace(claim.Proposition) == "" {
				rejected = append(rejected, claim)
				continue
			}
			if matchCount > 1 && attempt == 0 {
				ambiguous = append(ambiguous, claim)
				continue
			}
			claim.AnchorID = a.AnchorID
			claim.ClaimID = model.MintPersistentID("cl", c.BookID, c.SectionID, claim.AnchorID, claim.Proposer, claim.Proposition)
			if matchCount > 1 {
				claim.VerificationStatus = model.ClaimNeedsHumanReview
				a.Status = model.AnchorNeedsReview
				a.MigrationNote = fmt.Sprintf("ambiguous verbatim quote: %d occurrences in section %s", matchCount, t.sec.SectionID)
				a.CandidateBlockID = a.BlockID
				a.CandidateExact = a.Exact
				a.CandidatePrefix = a.Prefix
				a.CandidateSuffix = a.Suffix
			} else {
				claim.VerificationStatus = model.ClaimVerified
			}
			if !slices.Contains(c.Claims, claim) {
				if slices.ContainsFunc(c.Claims, func(existing model.Claim) bool { return existing.ClaimID == claim.ClaimID }) {
					base := claim.ClaimID
					n := 1
					for slices.ContainsFunc(c.Claims, func(existing model.Claim) bool { return existing.ClaimID == claim.ClaimID }) {
						claim.ClaimID = model.MintPersistentID("cl", base, fmt.Sprint(n))
						n++
					}
				}
				c.Claims = append(c.Claims, claim)
				anchors = append(anchors, *a)
			}
		}
		if len(rejected) == 0 && len(ambiguous) == 0 {
			break
		}
		if len(rejected) > 0 {
			bad, _ := json.Marshal(rejected)
			input += "\n仅修正以下无效 claims，使用本节逐字原文和合法 author_stance，无法核实则删除。\n" + string(bad)
		}
		if len(ambiguous) > 0 {
			ambJSON, _ := json.Marshal(ambiguous)
			input += "\n以下 claims 的原文片段在本节出现多次，请扩长 evidence_quote（包含紧邻前后文子句）以实现本节唯一定位；若确实无法唯一区分再原样返回。\n" + string(ambJSON)
		}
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
