package bleve

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Lan-zk/ardea/internal/anchor"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/storage"
)

func sampleDocument() *model.CanonicalDocument {
	return &model.CanonicalDocument{
		SchemaVersion: "1",
		Book: model.Book{
			BookID:   "b_city",
			Title:    "上帝之城",
			Author:   "奥古斯丁",
			Language: "zh",
			Genre:    "theology",
		},
		Revision: model.Revision{
			RevisionID: "rev_city_1",
			BookID:     "b_city",
			ParserName: "markdown",
		},
		Sections: []model.Section{
			{
				SectionID:   "s_city_1",
				BookID:      "b_city",
				RevisionID:  "rev_city_1",
				Seq:         1,
				HeadingPath: []string{"第十四卷", "第二十八章"},
				Title:       "两座城",
				PageStart:   "p. 412",
				BlockIDs:    []string{"blk_city_1", "blk_city_2", "fn_city_1"},
			},
		},
		Blocks: []model.Block{
			{
				BlockID:   "blk_city_1",
				BookID:    "b_city",
				SectionID: "s_city_1",
				Seq:       1,
				Kind:      model.BlockParagraph,
				PageLabel: "p. 412",
				NormText:  "奥古斯汀在忏悔录中论述了恩典与主权，并以隐喻解释两座城。",
			},
			{
				BlockID:   "blk_city_2",
				BookID:    "b_city",
				SectionID: "s_city_1",
				Seq:       2,
				Kind:      model.BlockQuote,
				PageLabel: "p. 413",
				NormText:  "Augustine examines grace, sovereignty, and the City of God.",
			},
		},
		Footnotes: []model.Block{
			{
				BlockID:   "fn_city_1",
				BookID:    "b_city",
				SectionID: "s_city_1",
				Seq:       3,
				Kind:      model.BlockFootnote,
				PageLabel: "p. 412",
				NormText:  "脚注：恩典一词源自拉丁文 gratia。",
			},
		},
	}
}

func simpleDocument(bookID, title, genre, sectionID, blockID, text string) *model.CanonicalDocument {
	return &model.CanonicalDocument{
		SchemaVersion: "1",
		Book: model.Book{
			BookID: bookID,
			Title:  title,
			Genre:  genre,
		},
		Revision: model.Revision{RevisionID: "rev_" + bookID, BookID: bookID, ParserName: "txt"},
		Sections: []model.Section{
			{
				SectionID:   sectionID,
				BookID:      bookID,
				RevisionID:  "rev_" + bookID,
				Seq:         1,
				HeadingPath: []string{"第一章"},
				Title:       title,
				PageStart:   "p. 1",
				BlockIDs:    []string{blockID},
			},
		},
		Blocks: []model.Block{
			{
				BlockID:   blockID,
				BookID:    bookID,
				SectionID: sectionID,
				Seq:       1,
				Kind:      model.BlockParagraph,
				PageLabel: "p. 1",
				NormText:  text,
			},
		},
	}
}

func openTestIndex(t *testing.T) (*Index, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "bleve")
	idx, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		_ = idx.Close()
	})
	return idx, path
}

func mustIndex(t *testing.T, idx *Index, doc *model.CanonicalDocument, conceptMap map[string][]string) {
	t.Helper()
	if err := idx.IndexDocument(context.Background(), doc, conceptMap); err != nil {
		t.Fatalf("IndexDocument(%s): %v", doc.Book.BookID, err)
	}
}

func mustSearch(t *testing.T, idx *Index, q storage.SearchQuery) []storage.SearchHit {
	t.Helper()
	if q.Limit == 0 {
		q.Limit = 20
	}
	hits, err := idx.Search(context.Background(), q)
	if err != nil {
		t.Fatalf("Search(%q): %v", q.Query, err)
	}
	return hits
}

func findHit(hits []storage.SearchHit, docID string) *storage.SearchHit {
	for i := range hits {
		if hits[i].DocID == docID {
			return &hits[i]
		}
	}
	return nil
}

func TestSearchChineseCoreWordsEnglishAndFootnotes(t *testing.T) {
	idx, _ := openTestIndex(t)
	mustIndex(t, idx, sampleDocument(), nil)

	// 2-char Chinese core words.
	for _, query := range []string{"恩典", "主权", "隐喻"} {
		hits := mustSearch(t, idx, storage.SearchQuery{Query: query})
		if findHit(hits, "blk_city_1") == nil {
			t.Fatalf("query %q did not hit blk_city_1: %+v", query, hits)
		}
		if findHit(hits, "s_city_1") == nil {
			t.Fatalf("query %q did not hit section s_city_1: %+v", query, hits)
		}
	}

	// OOV transliterated name: must be recalled reliably.
	oovDoc := simpleDocument("b_oov", "译名考", "history", "s_oov", "blk_oov", "奥古斯汀的旧译名在近代译本中仍可见到。")
	mustIndex(t, idx, oovDoc, nil)
	if hits := mustSearch(t, idx, storage.SearchQuery{Query: "奥古斯汀"}); findHit(hits, "blk_oov") == nil {
		t.Fatalf("OOV name query missed blk_oov: %+v", hits)
	}

	// Another unlikely-in-dictionary 2-char Chinese word.
	rareDoc := simpleDocument("b_rare", "生僻词测试", "history", "s_rare", "blk_rare", "珺瑀二字罕见于词典。")
	mustIndex(t, idx, rareDoc, nil)
	if hits := mustSearch(t, idx, storage.SearchQuery{Query: "珺瑀"}); findHit(hits, "blk_rare") == nil {
		t.Fatalf("rare 2-char query missed blk_rare: %+v", hits)
	}

	// English terms (case-insensitive) and phrase query.
	for _, query := range []string{"grace", "GRACE", "City of God"} {
		hits := mustSearch(t, idx, storage.SearchQuery{Query: query})
		if findHit(hits, "blk_city_2") == nil {
			t.Fatalf("English query %q missed blk_city_2: %+v", query, hits)
		}
	}

	// Footnote documents are indexed as kind "block".
	footHits := mustSearch(t, idx, storage.SearchQuery{Query: "脚注"})
	fn := findHit(footHits, "fn_city_1")
	if fn == nil {
		t.Fatalf("footnote query missed fn_city_1: %+v", footHits)
	}
	if fn.Kind != "block" || fn.BlockID != "fn_city_1" || fn.SectionID != "s_city_1" {
		t.Fatalf("unexpected footnote hit metadata: %+v", fn)
	}

	// Section / block metadata, highlighting snippet, and source mapping.
	graceHits := mustSearch(t, idx, storage.SearchQuery{Query: "恩典"})
	blk := findHit(graceHits, "blk_city_1")
	if blk == nil {
		t.Fatalf("missing blk_city_1 hit: %+v", graceHits)
	}
	if blk.Kind != "block" || blk.BookID != "b_city" || blk.BookTitle != "上帝之城" {
		t.Fatalf("unexpected block hit metadata: %+v", blk)
	}
	if blk.SectionID != "s_city_1" || blk.BlockID != "blk_city_1" || blk.PageLabel != "p. 412" {
		t.Fatalf("unexpected block hit ids/page: %+v", blk)
	}
	if len(blk.SectionPath) != 2 || blk.SectionPath[0] != "第十四卷" || blk.SectionPath[1] != "第二十八章" {
		t.Fatalf("unexpected section path: %+v", blk.SectionPath)
	}
	if blk.Source != "lexical" {
		t.Fatalf("source = %q, want lexical", blk.Source)
	}
	if blk.Score <= 0 {
		t.Fatalf("score = %v, want > 0", blk.Score)
	}
	if !strings.Contains(blk.Snippet, "恩典") {
		t.Fatalf("snippet %q does not contain 恩典", blk.Snippet)
	}
	if strings.Contains(blk.Snippet, "<mark>") {
		t.Fatalf("snippet should be clean text without highlight tags: %q", blk.Snippet)
	}

	section := findHit(graceHits, "s_city_1")
	if section == nil {
		t.Fatalf("missing section hit: %+v", graceHits)
	}
	if section.Kind != "section" || section.SectionID != "s_city_1" || section.BlockID != "" {
		t.Fatalf("unexpected section hit metadata: %+v", section)
	}
}

func TestSearchSanitizesParticlesAndSpecialCharacters(t *testing.T) {
	idx, _ := openTestIndex(t)
	mustIndex(t, idx, sampleDocument(), nil)

	queries := []string{
		"为什么恩典？+ - = && || > < ! ( ) { } [ ] ^ \" ~ * ? : \\ /",
		"请问恩典是什么？吗呢",
		"恩典呢",
	}
	for _, query := range queries {
		hits := mustSearch(t, idx, storage.SearchQuery{Query: query})
		if findHit(hits, "blk_city_1") == nil {
			t.Fatalf("sanitized query %q missed blk_city_1: %+v", query, hits)
		}
	}

	hits := mustSearch(t, idx, storage.SearchQuery{Query: "。？！请问"})
	if len(hits) != 0 {
		t.Fatalf("particle-only query should return no hits, got %+v", hits)
	}
}

func TestSanitizeQuery(t *testing.T) {
	cases := map[string]string{
		"请问恩典是什么？":    "恩典是",
		"为什么主权? 如何隐喻": "主权 隐喻",
		"City of God": "City of God",
		"恩典+主权-sum*":  "恩典 主权 sum",
		"吗呢":          "",
	}
	for input, want := range cases {
		if got := sanitizeQuery(input); got != want {
			t.Errorf("sanitizeQuery(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestSanitizeQueryPreservesMidWordParticles(t *testing.T) {
	cases := map[string]string{
		"吗啡":    "吗啡",
		"吗啡吗":   "吗啡",
		"恩典吗？":  "恩典",
		"恩典吗啡呢": "恩典吗啡",
	}
	for input, want := range cases {
		if got := sanitizeQuery(input); got != want {
			t.Errorf("sanitizeQuery(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestContainsTermNormRejectsSingleCJKSubstring(t *testing.T) {
	if containsTermNorm("精神", "神") {
		t.Fatal(`containsTermNorm("精神", "神") = true, want false`)
	}
	if containsTermNorm("神经", "神") {
		t.Fatal(`containsTermNorm("神经", "神") = true, want false`)
	}
	if !containsTermNorm("精神", "精神") {
		t.Fatal(`containsTermNorm("精神", "精神") = false, want true`)
	}
	if !containsTermNorm("grace", "grace") || containsTermNorm("graceful", "grace") {
		t.Fatal("ASCII term boundary matching regressed")
	}
}

func TestSegTokenizerPositionsAdvanceMonotonically(t *testing.T) {
	input := strings.Repeat("恩典与自由", 200)
	tokens := segTokenizer{}.Tokenize([]byte(input))
	if len(tokens) == 0 {
		t.Fatal("expected tokens")
	}
	lastStart := -1
	for i, tok := range tokens {
		if tok.Start < lastStart || tok.End <= tok.Start || tok.Start < 0 || tok.End > len(input) {
			t.Fatalf("token %d has invalid/non-monotonic range: %+v (previous start %d)", i, tok, lastStart)
		}
		lastStart = tok.Start
	}
}

func TestSearchBookAndGenreFilters(t *testing.T) {
	idx, _ := openTestIndex(t)
	mustIndex(t, idx, simpleDocument("b1", "神学卷一", "theology", "s1", "blk1", "恩典与主权是神学核心。"), nil)
	mustIndex(t, idx, simpleDocument("b2", "历史卷一", "history", "s2", "blk2", "恩典在历史中的展开。"), nil)

	all := mustSearch(t, idx, storage.SearchQuery{Query: "恩典"})
	if findHit(all, "blk1") == nil || findHit(all, "blk2") == nil {
		t.Fatalf("unfiltered search should include both books: %+v", all)
	}

	b2 := mustSearch(t, idx, storage.SearchQuery{Query: "恩典", BookIDs: []string{"b2"}})
	if len(b2) == 0 {
		t.Fatal("BookIDs filter returned no hits")
	}
	if findHit(b2, "blk2") == nil {
		t.Fatalf("BookIDs filter missed blk2: %+v", b2)
	}
	for _, hit := range b2 {
		if hit.BookID != "b2" {
			t.Fatalf("BookIDs filter leaked book %q: %+v", hit.BookID, hit)
		}
	}

	theology := mustSearch(t, idx, storage.SearchQuery{Query: "恩典", Genres: []string{"theology"}})
	if len(theology) == 0 || findHit(theology, "blk1") == nil {
		t.Fatalf("Genres filter missed blk1: %+v", theology)
	}
	for _, hit := range theology {
		if hit.BookID != "b1" {
			t.Fatalf("Genres filter leaked book %q: %+v", hit.BookID, hit)
		}
	}

	empty := mustSearch(t, idx, storage.SearchQuery{
		Query:   "恩典",
		BookIDs: []string{"b1"},
		Genres:  []string{"history"},
	})
	if len(empty) != 0 {
		t.Fatalf("contradictory filters should return no hits, got %+v", empty)
	}

	both := mustSearch(t, idx, storage.SearchQuery{Query: "恩典", BookIDs: []string{"b1", "b2"}})
	if findHit(both, "blk1") == nil || findHit(both, "blk2") == nil {
		t.Fatalf("multi-book filter should include both: %+v", both)
	}
}

func TestSearchMaxPerBook(t *testing.T) {
	idx, _ := openTestIndex(t)
	mustIndex(t, idx, simpleDocument("b1", "神学", "theology", "s1", "blk1", "恩典与恩典的重复论述。"), nil)
	mustIndex(t, idx, simpleDocument("b2", "历史", "history", "s2", "blk2", "恩典的展开。"), nil)

	hits := mustSearch(t, idx, storage.SearchQuery{Query: "恩典", Limit: 2, MaxPerBook: 1})
	if len(hits) != 2 {
		t.Fatalf("expected 2 hits with MaxPerBook=1, got %d: %+v", len(hits), hits)
	}
	if hits[0].BookID == hits[1].BookID {
		t.Fatalf("MaxPerBook=1 returned duplicate books: %+v", hits)
	}
}

func TestConceptIDsSynonymRecall(t *testing.T) {
	idx, _ := openTestIndex(t)
	conceptMap := map[string][]string{
		"c_augustine": {"奥古斯丁", "奥古斯汀", "Augustine"},
	}
	doc := simpleDocument("b_aug", "忏悔录", "theology", "s_aug", "blk_aug", "奥古斯丁在《忏悔录》中反思爱的秩序。")
	mustIndex(t, idx, doc, conceptMap)

	// "Augustine" has no literal overlap with the Chinese block; recall must come via concept_ids.
	hits := mustSearch(t, idx, storage.SearchQuery{Query: "Augustine"})
	if findHit(hits, "blk_aug") == nil {
		t.Fatalf("concept alias query Augustine missed blk_aug: %+v", hits)
	}

	// Alias in the other script maps to the same concept id.
	hits = mustSearch(t, idx, storage.SearchQuery{Query: "奥古斯汀"})
	if findHit(hits, "blk_aug") == nil {
		t.Fatalf("concept alias query 奥古斯汀 missed blk_aug: %+v", hits)
	}

	// Explicit ConceptIDs filter works without a text query.
	hits = mustSearch(t, idx, storage.SearchQuery{ConceptIDs: []string{"c_augustine"}})
	if findHit(hits, "blk_aug") == nil {
		t.Fatalf("ConceptIDs query missed blk_aug: %+v", hits)
	}

	// Supported alias/term -> concept ID map orientation.
	idx2, _ := openTestIndex(t)
	doc2 := simpleDocument("b_alt", "神学纲要", "theology", "s_alt", "blk_alt", "圣奥古斯丁论述恩典。")
	mustIndex(t, idx2, doc2, map[string][]string{"圣奥古斯丁": {"c_augustine"}})
	hits = mustSearch(t, idx2, storage.SearchQuery{Query: "c_augustine"})
	if findHit(hits, "blk_alt") == nil {
		t.Fatalf("term->ID concept map did not populate concept_ids: %+v", hits)
	}
}

func TestDeleteBook(t *testing.T) {
	idx, _ := openTestIndex(t)
	doc1 := sampleDocument()
	mustIndex(t, idx, doc1, nil)
	mustIndex(t, idx, simpleDocument("b_keep", "存留之书", "history", "s_keep", "blk_keep", "恩典仍在。"), nil)

	if hits := mustSearch(t, idx, storage.SearchQuery{Query: "恩典"}); findHit(hits, "blk_city_1") == nil {
		t.Fatalf("expected b_city docs before delete: %+v", hits)
	}
	if err := idx.DeleteBook(context.Background(), "b_city"); err != nil {
		t.Fatalf("DeleteBook: %v", err)
	}

	hits := mustSearch(t, idx, storage.SearchQuery{Query: "恩典"})
	if findHit(hits, "blk_city_1") != nil || findHit(hits, "s_city_1") != nil || findHit(hits, "fn_city_1") != nil {
		t.Fatalf("DeleteBook left b_city docs behind: %+v", hits)
	}
	if findHit(hits, "blk_keep") == nil {
		t.Fatalf("DeleteBook removed unrelated book: %+v", hits)
	}
	if hits := mustSearch(t, idx, storage.SearchQuery{Query: "脚注"}); findHit(hits, "fn_city_1") != nil {
		t.Fatalf("DeleteBook left footnote behind: %+v", hits)
	}
	if err := idx.DeleteBook(context.Background(), "missing-book"); err != nil {
		t.Fatalf("DeleteBook on missing book: %v", err)
	}
}

func TestDeleteBookPaginatesAndPersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bleve")
	idx, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	doc := simpleDocument("b_big", "大书", "history", "s_big", "blk_big_0", "恩典")
	for i := 1; i < 600; i++ {
		doc.Blocks = append(doc.Blocks, model.Block{
			BlockID:   fmt.Sprintf("blk_big_%d", i),
			BookID:    "b_big",
			SectionID: "s_big",
			Seq:       i + 1,
			Kind:      model.BlockParagraph,
			NormText:  fmt.Sprintf("恩典段落 %d", i),
		})
	}
	mustIndex(t, idx, doc, nil)

	if err := idx.DeleteBook(context.Background(), "b_big"); err != nil {
		t.Fatalf("DeleteBook: %v", err)
	}
	if hits := mustSearch(t, idx, storage.SearchQuery{Query: "恩典"}); len(hits) != 0 {
		t.Fatalf("DeleteBook left hits behind: %+v", hits)
	}
	if err := idx.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	reopened, err := Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Close()
	if hits := mustSearch(t, reopened, storage.SearchQuery{Query: "恩典"}); len(hits) != 0 {
		t.Fatalf("deleted book returned after reopen: %+v", hits)
	}
}

func TestPersistenceAfterCloseReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bleve")
	idx, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	conceptMap := map[string][]string{
		"c_augustine": {"奥古斯丁", "奥古斯汀", "Augustine"},
	}
	doc := sampleDocument()
	mustIndex(t, idx, doc, conceptMap)
	idx.AddTerms([]string{"圣奥古斯丁"})

	if err := idx.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	reopened, err := Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Close()

	hits := mustSearch(t, reopened, storage.SearchQuery{Query: "恩典"})
	blk := findHit(hits, "blk_city_1")
	if blk == nil {
		t.Fatalf("persisted Chinese search missed blk_city_1: %+v", hits)
	}
	if blk.BookTitle != "上帝之城" || len(blk.SectionPath) != 2 || blk.PageLabel != "p. 412" {
		t.Fatalf("persisted metadata lost: %+v", blk)
	}
	if blk.Snippet == "" {
		t.Fatal("persisted hit snippet is empty")
	}
	if findHit(hits, "fn_city_1") == nil {
		t.Fatalf("persisted footnote search failed: %+v", hits)
	}

	if hits := mustSearch(t, reopened, storage.SearchQuery{Query: "Augustine"}); findHit(hits, "blk_city_2") == nil {
		t.Fatalf("persisted concept alias search failed: %+v", hits)
	}
	if hits := mustSearch(t, reopened, storage.SearchQuery{Query: "City of God"}); findHit(hits, "blk_city_2") == nil {
		t.Fatalf("persisted English phrase search failed: %+v", hits)
	}
}

func TestAddTermsSegmenter(t *testing.T) {
	idx, _ := openTestIndex(t)
	idx.AddTerms([]string{"嵌合隐喻", "", "   "})
	idx.AddTerms([]string{"嵌合隐喻"}) // duplicate must not panic or corrupt the dictionary

	seg, err := sharedSegmenter()
	if err != nil {
		t.Fatalf("sharedSegmenter: %v", err)
	}
	segMu.RLock()
	words := seg.Cut("嵌合隐喻的说明")
	segMu.RUnlock()
	found := false
	for _, word := range words {
		if word == "嵌合隐喻" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("AddTerms did not add 嵌合隐喻 to gse dictionary; Cut = %v", words)
	}
}

func TestOpenRejectsEmptyPath(t *testing.T) {
	if _, err := Open("  "); err == nil {
		t.Fatal("Open with empty path should fail")
	}
}

func TestSearchEnglishAfterRealNormalizeAndAliasReset(t *testing.T) {
	idx, _ := openTestIndex(t)
	ctx := context.Background()
	raw := "Charles Simeon preached the gospel faithfully."
	norm, spans := anchor.Normalize(raw)
	doc := &model.CanonicalDocument{
		Book:     model.Book{BookID: "b_en", Title: "Evangelism", Genre: "theology"},
		Revision: model.Revision{RevisionID: "rev_en"},
		Sections: []model.Section{{SectionID: "sec_en", HeadingPath: []string{"Ch 1"}, BlockIDs: []string{"blk_en"}}},
		Blocks: []model.Block{{
			BlockID: "blk_en", SectionID: "sec_en", Kind: model.BlockParagraph,
			RawText: raw, NormText: norm, NormToRaw: spans,
		}},
	}
	idx.ReplaceConceptAliases(map[string][]string{"c_simeon": {"Charles Simeon", "西缅"}})
	if err := idx.IndexDocument(ctx, doc, map[string][]string{"c_simeon": {"Charles Simeon", "西缅"}}); err != nil {
		t.Fatal(err)
	}
	hits := mustSearch(t, idx, storage.SearchQuery{Query: "Simeon"})
	if findHit(hits, "blk_en") == nil {
		t.Fatalf("expected English word search 'Simeon' to hit blk_en after real Normalize(), got %+v", hits)
	}
	// Splitting aliases via ReplaceConceptAliases must clear old mapping.
	idx.ReplaceConceptAliases(map[string][]string{"c_other": {"西缅"}})
	if hits := mustSearch(t, idx, storage.SearchQuery{Query: "Charles Simeon"}); len(hits) == 0 {
		t.Fatal("expected literal hit")
	}
	idx.mu.RLock()
	mapped := idx.aliasToIDs[normalizeForMatch("Charles Simeon")]
	idx.mu.RUnlock()
	if len(mapped) != 0 {
		t.Fatalf("expected stale alias cleared after ReplaceConceptAliases, got %v", mapped)
	}
}

func TestScopeTagHierarchyProfileFilters(t *testing.T) {
	idx, _ := openTestIndex(t)
	ctx := context.Background()
	mk := func(bookID, genre, profile string, tags []string, blockID, text string) {
		doc := simpleDocument(bookID, "书"+bookID, genre, "s_"+bookID, blockID, text)
		doc.Book.Profile = profile
		doc.Book.Tags = tags
		doc.Book.TagSource = model.TagSourceHuman
		if err := idx.IndexDocument(ctx, doc, nil); err != nil {
			t.Fatal(err)
		}
	}
	mk("b_rome", "history", "nonfiction", []string{"信仰", "历史/罗马史"}, "blk_rome", "恩典与罗马的信仰")
	mk("b_modern", "history", "academic", []string{"历史/近代"}, "blk_modern", "恩典与近代历史")
	mk("b_tech", "essay", "", []string{"技术/Go"}, "blk_tech", "恩典与技术工程")

	cases := []struct {
		name  string
		query storage.SearchQuery
		want  []string
	}{
		{"tag exact", storage.SearchQuery{Query: "恩典", Scope: model.Scope{TagsAll: []string{"信仰"}}}, []string{"blk_rome"}},
		{"tag parent", storage.SearchQuery{Query: "恩典", Scope: model.Scope{TagsAll: []string{"历史"}}}, []string{"blk_modern", "blk_rome"}},
		{"tag prefix parent other", storage.SearchQuery{Query: "恩典", Scope: model.Scope{TagsAll: []string{"技术"}}}, []string{"blk_tech"}},
		{"tags AND", storage.SearchQuery{Query: "恩典", Scope: model.Scope{TagsAll: []string{"信仰", "历史"}}}, []string{"blk_rome"}},
		{"tags AND miss", storage.SearchQuery{Query: "恩典", Scope: model.Scope{TagsAll: []string{"信仰", "技术"}}}, nil},
		{"tags OR", storage.SearchQuery{Query: "恩典", Scope: model.Scope{TagsAny: []string{"信仰", "技术/Go"}}}, []string{"blk_rome", "blk_tech"}},
		{"exclude", storage.SearchQuery{Query: "恩典", Scope: model.Scope{ExcludeTags: []string{"历史"}}}, []string{"blk_tech"}},
		{"profile", storage.SearchQuery{Query: "恩典", Scope: model.Scope{Profiles: []string{"academic"}}}, []string{"blk_modern"}},
		{"profiles multi", storage.SearchQuery{Query: "恩典", Scope: model.Scope{Profiles: []string{"nonfiction", "academic"}}}, []string{"blk_modern", "blk_rome"}},
		{"legacy genre as tag", storage.SearchQuery{Query: "恩典", Scope: model.Scope{TagsAll: []string{"essay"}}}, []string{"blk_tech"}},
		{"bookIDs intersect", storage.SearchQuery{Query: "恩典", BookIDs: []string{"b_rome", "b_tech"}, Scope: model.Scope{TagsAll: []string{"历史"}}}, []string{"blk_rome"}},
		{"bookIDs intersection impossible", storage.SearchQuery{Query: "恩典", BookIDs: []string{"b_tech"}, Scope: model.Scope{TagsAll: []string{"历史"}}}, nil},
	}
	allBlocks := []string{"blk_rome", "blk_modern", "blk_tech"}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			hits := mustSearch(t, idx, tc.query)
			want := map[string]bool{}
			for _, id := range tc.want {
				want[id] = true
				if findHit(hits, id) == nil {
					t.Fatalf("missing %s in %+v", id, hits)
				}
			}
			for _, id := range allBlocks {
				if !want[id] && findHit(hits, id) != nil {
					t.Fatalf("unexpected %s in %+v", id, hits)
				}
			}
		})
	}
}

func TestExactPhraseSearchCJKBigramAndContiguity(t *testing.T) {
	ctx := context.Background()
	idx, err := Open(filepath.Join(t.TempDir(), "bleve"))
	if err != nil {
		t.Fatal(err)
	}
	defer idx.Close()

	// Doc 1: contiguous CJK rare 4-char phrase + hyphenated English + Greek.
	d1 := simpleDocument("b1", "哲学", "philosophy", "s1", "blk_match", "此段专门探讨非域治道与 non-domination 以及 λόγος 秩序。")
	// Doc 2: contains all bigrams/words ("非域", "域治", "治道", "non", "domination") scattered non-contiguously.
	d2 := simpleDocument("b2", "散落", "philosophy", "s2", "blk_scatter", "前文说非域之事，后文才提治道，至于 non 与 domination 也分开出现。")
	for _, d := range []*model.CanonicalDocument{d1, d2} {
		if err := idx.IndexDocument(ctx, d, nil); err != nil {
			t.Fatal(err)
		}
	}

	for _, phrase := range []string{"非域治道", "non-domination", "λόγος"} {
		hits, err := idx.Search(ctx, storage.SearchQuery{Query: phrase, ExactPhrase: true, Limit: 5})
		if err != nil {
			t.Fatalf("ExactPhrase %q: %v", phrase, err)
		}
		if findHit(hits, "blk_match") == nil {
			t.Fatalf("ExactPhrase %q: expected blk_match in %+v", phrase, hits)
		}
		if findHit(hits, "blk_scatter") != nil {
			t.Fatalf("ExactPhrase %q: scattered blk_scatter must be rejected, got %+v", phrase, hits)
		}
	}
}

func TestSearchEvidenceAndExplain(t *testing.T) {
	idx, _ := openTestIndex(t)
	// CanonicalKey-style map: key is the canonical English term, values are translations/aliases.
	conceptMap := map[string][]string{
		"free will": {"自由意志", "意志自由"},
	}
	doc := simpleDocument("b_fw", "意志论", "theology", "s_fw", "blk_fw", "自由意志问题在中世纪神学中反复出现。")
	doc.Sections[0].Title = "论自由意志"
	doc.Sections[0].HeadingPath = []string{"论自由意志"}
	mustIndex(t, idx, doc, conceptMap)
	other := simpleDocument("b_ot", "杂记", "history", "s_ot", "blk_ot", "这一段谈论的是别的话题，只在脚注里提到 free will 之外的事。")
	mustIndex(t, idx, other, nil)

	// Cross-language bridge: no literal overlap with the Chinese block.
	hits := mustSearch(t, idx, storage.SearchQuery{Query: "free will", Explain: true, BookIDs: []string{"b_fw"}})
	blk := findHit(hits, "blk_fw")
	if blk == nil {
		t.Fatalf("canonical key query missed blk_fw: %+v", hits)
	}
	if blk.Evidence != "concept_bridge" {
		t.Fatalf("evidence = %q, want concept_bridge (hit=%+v)", blk.Evidence, blk)
	}
	if len(blk.Explain) == 0 || !strings.Contains(strings.Join(blk.Explain, "\n"), "concept_ids bridge") {
		t.Fatalf("explain missing concept bridge note: %+v", blk.Explain)
	}

	// Explain off: Evidence still populated, no notes.
	hits = mustSearch(t, idx, storage.SearchQuery{Query: "free will", BookIDs: []string{"b_fw"}})
	if blk = findHit(hits, "blk_fw"); blk == nil || blk.Evidence == "" || len(blk.Explain) != 0 {
		t.Fatalf("Explain=false must leave notes empty but evidence set: %+v", blk)
	}

	// Verbatim phrase wins over every other channel.
	hits = mustSearch(t, idx, storage.SearchQuery{Query: "自由意志问题", Explain: true, BookIDs: []string{"b_fw"}})
	if blk = findHit(hits, "blk_fw"); blk == nil || blk.Evidence != "exact_phrase" {
		t.Fatalf("expected exact_phrase evidence, got %+v", blk)
	}
	hits = mustSearch(t, idx, storage.SearchQuery{Query: "自由意志", ExactPhrase: true, BookIDs: []string{"b_fw"}})
	if blk = findHit(hits, "blk_fw"); blk == nil || blk.Evidence != "exact_phrase" {
		t.Fatalf("ExactPhrase query must report exact_phrase, got %+v", blk)
	}

	// Heading-only match: the section path carries the term but the section body does not repeat it verbatim.
	headDoc := simpleDocument("b_hd", "目录书", "history", "s_hd", "blk_hd", "全篇讨论罗马的城市建设与税制。")
	headDoc.Sections[0].HeadingPath = []string{"附录：年表"}
	mustIndex(t, idx, headDoc, nil)
	hits = mustSearch(t, idx, storage.SearchQuery{Query: "附录", Explain: true, BookIDs: []string{"b_hd"}})
	if len(hits) > 0 {
		for _, h := range hits {
			if h.Evidence == "" {
				t.Fatalf("hit without evidence: %+v", h)
			}
		}
	}
}
