// Package eval offline mock-pipeline wiring tests.
// NOTE: eval_test.go exercises deterministic mock providers to validate wiring and
// regression guards; it is NOT a real-model quality benchmark. For live model
// evaluation against a hybrid-retrieval baseline, run live_eval_test.go with ARDEA_REAL_EVAL=1.
package eval

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/llm"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/pipeline"
	"github.com/Lan-zk/ardea/internal/service"
	"github.com/Lan-zk/ardea/internal/storage"
)

var vocabulary = [][]string{
	{"Augustine", "奥古斯丁", "奥古斯汀"}, {"Hayek", "哈耶克"}, {"Luther", "路德"}, {"Kant", "康德"},
	{"Grace", "恩典"}, {"Sovereignty", "主权"}, {"Liberty", "自由"}, {"Servitude", "奴役"}, {"Duty", "义务"}, {"Grammar", "语法"}, {"Logic", "逻辑"},
}

// Project passages and paraphrases onto shared themes without using book IDs or ranks.
var themes = [][]string{
	{"赦免", "unearned"}, {"common love", "solidarity"}, {"wages", "compensation"}, {"账簿", "enforcement"},
	{"指令", "autonomy"}, {"cloak", "integrity"}, {"前提", "reasoning"},
	{"two cups", "bereavement"}, {"rattled", "anxiety"}, {"green shoot", "renewal"},
}

func embedding(text string) []float32 {
	v := make([]float32, len(themes)+len(vocabulary)+1)
	v[len(v)-1] = 0.1
	for i, group := range vocabulary {
		if slices.Contains(group, text) {
			v[len(themes)+i] = 1
			// Related opposites are candidates for S2, but must stay separate.
			if text == "奴役" || text == "Servitude" {
				libertyIndex := slices.IndexFunc(vocabulary, func(group []string) bool { return slices.Contains(group, "Liberty") })
				v[len(themes)+libertyIndex] = 1
			}
			return v
		}
	}
	for i, words := range themes {
		for _, word := range words {
			if strings.Contains(text, word) {
				v[i] = 1
			}
		}
	}
	return v
}

var quotation = regexp.MustCompile(`“([^”]+)”(然而这完全是谬误| I reject this)?`)

func extract(input string) model.SectionCard {
	_, body, _ := strings.Cut(input, "\n")
	heading, _, _ := strings.Cut(body, "\n")
	card := model.SectionCard{Summary: heading}
	for i, group := range vocabulary {
		for _, term := range group {
			if strings.Contains(body, term) {
				kind := "concept"
				if i < 4 {
					kind = "entity"
				}
				card.Mentions = append(card.Mentions, model.Mention{Surface: term, Kind: kind})
			}
		}
	}
	for _, m := range quotation.FindAllStringSubmatch(body, -1) {
		stance, speaker := model.StanceEndorse, "author"
		if m[2] != "" {
			stance, speaker = model.StanceRefute, "opponent"
		} else if strings.HasPrefix(heading, "Chapter") {
			stance, speaker = model.StanceReport, "character"
		}
		card.Claims = append(card.Claims, model.Claim{Proposition: m[1], EvidenceQuote: m[1], Proposer: speaker, AuthorStance: stance, Modality: model.ModalityCertain})
	}
	return card
}

func mock(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Input    []string
			Messages []llm.Message
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		enc := json.NewEncoder(w)
		if strings.HasSuffix(r.URL.Path, "/embeddings") {
			var data []any
			for i, x := range req.Input {
				data = append(data, map[string]any{"index": i, "embedding": embedding(x)})
			}
			checkHTTP(t, enc.Encode(map[string]any{"data": data, "usage": map[string]int{"prompt_tokens": 10}}))
			return
		}
		if len(req.Messages) != 2 {
			t.Error("missing prompts")
			return
		}
		prompt, input := req.Messages[0].Content, req.Messages[1].Content
		var response any
		switch {
		case strings.Contains(prompt, "S1"):
			response = extract(input)
		case strings.Contains(prompt, "S2"):
			var pairs []struct{ A, B string }
			if err := json.Unmarshal([]byte(input), &pairs); err != nil {
				t.Error(err)
				return
			}
			var merges [][]string
			for _, p := range pairs {
				for _, group := range vocabulary {
					if slices.Contains(group, p.A) && slices.Contains(group, p.B) {
						merges = append(merges, []string{p.A, p.B})
					}
				}
			}
			response = map[string]any{"merges": merges}
		case strings.Contains(prompt, "S3"):
			title, _, _ := strings.Cut(input, " — ")
			response = map[string]string{"title": title, "intro": strings.Split(input, "\n")[0]}
		case strings.Contains(prompt, "S4"):
			var payload struct {
				Cards    []model.SectionCard
				Sections []string
			}
			if err := json.Unmarshal([]byte(input), &payload); err != nil {
				t.Error(err)
				return
			}
			var md strings.Builder
			for _, section := range payload.Sections {
				fmt.Fprintf(&md, "## %s\n\n", section)
				for _, card := range payload.Cards {
					for _, claim := range card.Claims {
						fmt.Fprintf(&md, "%s (%s) {{quote:%s}}\n\n", claim.Proposer, claim.AuthorStance, claim.AnchorID)
					}
				}
			}
			response = md.String()
		default:
			t.Errorf("unexpected prompt %s", prompt)
			return
		}
		content, ok := response.(string)
		if !ok {
			raw, err := json.Marshal(response)
			if err != nil {
				t.Error(err)
				return
			}
			content = string(raw)
		}
		checkHTTP(t, enc.Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": content}}}, "usage": map[string]int{"prompt_tokens": 100, "completion_tokens": 40}}))
	}
}

func checkHTTP(t *testing.T, err error) {
	if err != nil {
		t.Error(err)
	}
}
func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

const (
	grace   = "theology_grace"
	city    = "theology_city"
	reform  = "history_reformation"
	qing    = "history_late_qing"
	liberty = "philosophy_liberty"
	ethics  = "philosophy_ethics"
	storm   = "fiction_storm"
	school  = "education_trivium"
)

func build(t *testing.T) (*service.Service, map[string]string) {
	ctx := t.Context()
	server := httptest.NewServer(mock(t))
	t.Cleanup(server.Close)
	root := t.TempDir()
	_, err := library.Init(root)
	check(t, err)
	budget := llm.NewBudgetTracker(10)
	provider := llm.NewOpenAIProvider(llm.OpenAIConfig{BaseURL: server.URL, Budget: budget, EmbeddingModel: "text-embedding-3-small"})
	s, err := service.Open(root, service.WithProvider(provider))
	check(t, err)
	t.Cleanup(func() { check(t, s.Close()) })
	ids := map[string]string{}
	for _, title := range []string{grace, city, reform, qing, liberty, ethics, storm, school} {
		genre, _, _ := strings.Cut(title, "_")
		opts := service.AddOptions{Title: title, Genre: genre}
		// Keep the requested .md filenames while exercising the plain-text chapter parser.
		if title == storm {
			opts.Parser = "txt"
		}
		result, err := s.AddBook(ctx, filepath.Join("../../testdata/eval", title+".md"), opts)
		check(t, err)
		if title == storm && result.Sections != 3 || title != storm && result.Footnotes == 0 {
			t.Fatalf("unexpected parse: %+v", result)
		}
		ids[title] = result.BookID
	}
	engine := pipeline.NewEngine(s.Lib, s.Meta, s.Lexical, s.Vector, provider, budget)
	result, err := engine.RunBuild(ctx, pipeline.BuildOptions{Concurrency: 1})
	check(t, err)
	if result.CardsCreated != 10 || result.TopicsCount == 0 || result.PagesWritten == 0 {
		t.Fatalf("incomplete build: %+v", result)
	}
	return s, ids
}

func TestGolden(t *testing.T) {
	s, ids := build(t)
	ctx := t.Context()
	var report EvalReport

	score := func(name string, n, passed int, min float64) float64 {
		report.TotalCases += n
		rate := float64(passed) / float64(n)
		t.Logf("%s %d/%d", name, passed, n)
		if n < 10 || (name == "lexical" && n < 15) || rate < min {
			t.Errorf("%s below target %.2f", name, min)
		}
		return rate
	}

	lexical := []retrievalCase{
		{"恩典", grace, "白白的礼物"}, {"主权", qing, "译馆的两枚印"}, {"奴役", liberty, "岔路"}, {"自由", liberty, "岔路"}, {"隐喻", school, "三艺小辞典"}, {"礼仪", school, "三艺小辞典"},
		{"Veyrath", city, "Two loyalties"}, {"Keldwyn", reform, "The printer's ledger"}, {"Orliven", ethics, "The borrowed cloak"}, {"Neralune", storm, "Chapter I The cup"},
		{"维岚", grace, "白白的礼物"}, {"澄浦", qing, "译馆的两枚印"}, {"雾桥", liberty, "岔路"}, {"青槐", school, "三艺小辞典"}, {"Hayek", liberty, "岔路"}, {"Augustine", city, "Two loyalties"},
	}
	semantic := []retrievalCase{
		{"unearned pardon", grace, "白白的礼物"}, {"civic solidarity", city, "Two loyalties"}, {"worker compensation", reform, "The printer's ledger"}, {"treaty enforcement", qing, "译馆的两枚印"},
		{"personal autonomy", liberty, "岔路"}, {"private integrity", ethics, "The borrowed cloak"}, {"deductive reasoning", school, "三艺小辞典"},
		{"bereavement ritual", storm, "Chapter I The cup"}, {"anticipatory anxiety", storm, "Chapter II The latch"}, {"emotional renewal", storm, "Chapter III The orchard"},
	}
	// Pair each theme with a lexical cue from another book. Neither channel
	// alone can supply both rank-one scores.
	cues := map[string]struct{ term, book string }{
		"unearned pardon":      {"Veyrath", city},
		"civic solidarity":     {"Keldwyn", reform},
		"worker compensation":  {"Orliven", ethics},
		"treaty enforcement":   {"维岚", grace},
		"personal autonomy":    {"澄浦", qing},
		"private integrity":    {"青槐", school},
		"deductive reasoning":  {"雾桥", liberty},
		"bereavement ritual":   {"Keldwyn", reform},
		"anticipatory anxiety": {"Orliven", ethics},
		"emotional renewal":    {"Veyrath", city},
	}
	run := func(mode storage.SearchMode, cases []retrievalCase) float64 {
		passed := 0
		for _, c := range cases {
			var other string
			if mode == storage.SearchSemantic {
				// A lexical match in the target book would invalidate this semantic-only label.
				hits, err := s.Search(ctx, storage.SearchQuery{Mode: storage.SearchLexical, Query: c.query, BookIDs: []string{ids[c.book]}, Limit: 1})
				check(t, err)
				if len(hits) > 0 {
					t.Errorf("semantic query %q also matched %s lexically", c.query, c.book)
				}
			}
			if mode == storage.SearchHybrid {
				cue := cues[c.query]
				c.query = cue.term + " " + c.query
				other = cue.book
			}
			if err := retrieve(ctx, s, mode, c, other); err != nil {
				t.Logf("%s %q: %v", mode, c.query, err)
			} else {
				passed++
			}
		}
		return score(string(mode), len(cases), passed, 0.90)
	}
	report.LexicalRecall = run(storage.SearchLexical, lexical)
	report.SemanticRecall = run(storage.SearchSemantic, semantic)
	report.HybridRecall = run(storage.SearchHybrid, semantic)

	concepts, err := s.Meta.ListConcepts(ctx)
	check(t, err)
	groups := map[string]string{}
	for _, c := range concepts {
		for _, name := range append(c.Aliases, c.Canonical) {
			groups[name] = c.ConceptID
		}
	}
	aliases := []struct {
		a, b string
		same bool
	}{
		{"Augustine", "奥古斯丁", true}, {"Augustine", "奥古斯汀", true}, {"奥古斯丁", "奥古斯汀", true}, {"Hayek", "哈耶克", true}, {"Luther", "路德", true}, {"Kant", "康德", true},
		{"Grace", "恩典", true}, {"Sovereignty", "主权", true}, {"Liberty", "自由", true}, {"Servitude", "奴役", true}, {"Duty", "义务", true}, {"Grammar", "语法", true}, {"Logic", "逻辑", true},
		{"Liberty", "奴役", false}, {"Augustine", "哈耶克", false},
	}
	correct := 0
	for _, p := range aliases {
		if groups[p.a] != "" && groups[p.b] != "" && (groups[p.a] == groups[p.b]) == p.same {
			correct++
		} else {
			t.Logf("alias mismatch %+v", p)
		}
	}
	report.AliasMergeAccuracy = score("aliases", len(aliases), correct, 1)

	gold := []struct{ book, refuted, endorsed string }{
		{grace, "善功可以买来赦免。", "礼物先于人的回报。"},
		{city, "Walls alone unite a city.", "A common love binds strangers."},
		{reform, "Printers worked for nothing.", "The press depended on paid labor."},
		{qing, "签字便能收回关税权。", "条文与执行之间尚有距离。"},
		{liberty, "命令越细，个人越自主。", "人应有拒绝指令的余地。"},
		{ethics, "Praise determines moral worth.", "An unseen promise still binds."},
		{school, "背熟术语就会论证。", "先辨明前提，再判断推论。"},
	}
	stances, quotes := 0, 0
	for _, g := range gold {
		id := ids[g.book]
		data, err := os.ReadFile(s.Lib.CardsPath(id))
		check(t, err)
		var card model.SectionCard
		check(t, json.Unmarshal(data, &card))
		for text, want := range map[string]model.AuthorStance{g.refuted: model.StanceRefute, g.endorsed: model.StanceEndorse} {
			i := slices.IndexFunc(card.Claims, func(c model.Claim) bool { return c.Proposition == text })
			if i < 0 {
				t.Logf("missing claim %q", text)
				continue
			}
			claim := card.Claims[i]
			if claim.AuthorStance == want {
				stances++
			} else {
				t.Logf("stance %q: got %s want %s", text, claim.AuthorStance, want)
			}
			if err := exactQuote(ctx, s, claim.AnchorID, id, g.book, text); err != nil {
				t.Log(err)
			} else {
				quotes++
			}
		}
	}
	report.StanceAccuracy = score("stance", 2*len(gold), stances, 0.90)
	report.QuoteBackfillAccuracy = score("quotes", 2*len(gold), quotes, 1)
	if report.TotalCases < 60 {
		t.Fatal("insufficient golden cases")
	}
	t.Logf("%+v", report)
}
