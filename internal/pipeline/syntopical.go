package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Lan-zk/ardea/internal/model"
)

// SyntopicalOptions selects the question/issues and optional scope for a
// question-triggered cross-book matrix. NeutralTerms is an optional caller
// supplied ephemeral vocabulary; it is never persisted.
type SyntopicalOptions struct {
	Question     string           `json:"question,omitempty"`
	Issue        string           `json:"issue,omitempty"`
	Issues       []string         `json:"issues,omitempty"`
	Terms        []string         `json:"terms,omitempty"`
	BookIDs      []string         `json:"book_ids,omitempty"`
	WorkIDs      []string         `json:"work_ids,omitempty"`
	Scope        model.Scope      `json:"scope,omitempty"`
	NeutralTerms []NeutralTermMap `json:"neutral_terms,omitempty"`
	MaxWorks     int              `json:"max_works,omitempty"`
}

// TranslationPosition preserves one book/translation's original term,
// definition anchor, scope, conditions, revision and stance.
type TranslationPosition struct {
	BookID             string    `json:"book_id"`
	BookTitle          string    `json:"book_title,omitempty"`
	WorkID             string    `json:"work_id"`
	RevisionID         string    `json:"revision_id,omitempty"`
	Language           string    `json:"language,omitempty"`
	Contributor        string    `json:"contributor,omitempty"`
	ContributorRole    string    `json:"contributor_role,omitempty"`
	OriginalTerm       string    `json:"original_term"`
	Definition         string    `json:"definition,omitempty"`
	DefinitionAnchorID string    `json:"definition_anchor_id,omitempty"`
	AnchorID           string    `json:"anchor_id,omitempty"`
	AnchorIDs          []string  `json:"anchor_ids,omitempty"`
	Scope              string    `json:"scope,omitempty"`
	Conditions         []string  `json:"conditions,omitempty"`
	Stance             string    `json:"stance,omitempty"`
	Proposition        string    `json:"proposition,omitempty"`
	EvidenceQuote      string    `json:"evidence_quote,omitempty"`
	ClaimID            string    `json:"claim_id,omitempty"`
	CardID             string    `json:"card_id,omitempty"`
	UnitID             string    `json:"unit_id,omitempty"`
	SectionID          string    `json:"section_id,omitempty"`
	RevisionTimestamp  time.Time `json:"revision_timestamp,omitempty"`
}

// NeutralTermMapping binds an ephemeral neutral comparative term to one
// original position; it is a display aid only and never a global synonym.
type NeutralTermMapping struct {
	NeutralTerm        string    `json:"neutral_term"`
	BookID             string    `json:"book_id,omitempty"`
	BookTitle          string    `json:"book_title,omitempty"`
	WorkID             string    `json:"work_id,omitempty"`
	RevisionID         string    `json:"revision_id,omitempty"`
	OriginalTerm       string    `json:"original_term,omitempty"`
	DefinitionAnchorID string    `json:"definition_anchor_id,omitempty"`
	AnchorID           string    `json:"anchor_id,omitempty"`
	Scope              string    `json:"scope,omitempty"`
	Conditions         []string  `json:"conditions,omitempty"`
	Stance             string    `json:"stance,omitempty"`
	RevisionTimestamp  time.Time `json:"revision_timestamp,omitempty"`
}

// NeutralTermMap is a temporary comparative coordinate for one issue.
type NeutralTermMap struct {
	NeutralTerm   string               `json:"neutral_term"`
	Term          string               `json:"term,omitempty"`
	Issue         string               `json:"issue,omitempty"`
	OriginalTerms []string             `json:"original_terms,omitempty"`
	Mappings      []NeutralTermMapping `json:"mappings"`
}

// SyntopicalCell is one issue × work_id comparison result. Translations
// drills down to the per-book positions aggregated under the work_id.
type SyntopicalCell struct {
	Issue        string                    `json:"issue"`
	WorkID       string                    `json:"work_id"`
	Status       string                    `json:"status"`
	Label        string                    `json:"label"`
	Reason       string                    `json:"reason,omitempty"`
	Display      model.ReaderDisplayBadge  `json:"display"`
	ScopeNote    model.ScopeDisplayContext `json:"scope_note"`
	BookIDs      []string                  `json:"book_ids,omitempty"`
	AnchorIDs    []string                  `json:"anchor_ids,omitempty"`
	Translations []TranslationPosition     `json:"translations"`
}

// SyntopicalIssue is one issue row containing its work_id columns.
type SyntopicalIssue struct {
	Issue string                    `json:"issue"`
	Terms []string                  `json:"terms,omitempty"`
	Cells []SyntopicalCell          `json:"cells"`
	Works map[string]SyntopicalCell `json:"works,omitempty"`
}

// SyntopicalReport is an ephemeral cross-book matrix; callers may serialize it
// but Ardea never writes neutral terms into curation aliases or taxonomy.
type SyntopicalReport struct {
	Question     string                               `json:"question,omitempty"`
	Issues       []SyntopicalIssue                    `json:"issues"`
	Matrix       map[string]map[string]SyntopicalCell `json:"matrix"`
	NeutralTerms []NeutralTermMap                     `json:"neutral_terms"`
	ScopeBooks   []string                             `json:"scope_books,omitempty"`
	TotalWorks   int                                  `json:"total_works,omitempty"`
	OmittedWorks int                                  `json:"omitted_works,omitempty"`
}

const (
	SyntopicalStatusConflict        = "conflict"
	SyntopicalStatusSupport         = "support"
	SyntopicalStatusConditional     = "conditional"
	SyntopicalStatusIncommensurable = "incommensurable"
	SyntopicalStatusNotFound        = "not_found_in_audited_scope"
	SyntopicalNotFoundLabel         = "本次已核范围未找到直接依据"
)

type syntopicalBook struct {
	book  model.Book
	work  string
	cards []model.SectionCard
	units []model.EvidenceUnit
}

type syntopicalPosition struct {
	TranslationPosition
	senseKey      string
	conditionKey  string
	scopeKey      string
	polarity      int
	issueTerm     string
	hasDefinition bool
}

var (
	reSyntopicalConditionClause = regexp.MustCompile(`(?i)(如果|若|当|只要|除非|前提|条件|情况下|when|if|unless|provided|only if)`)
	reSyntopicalDefinition      = regexp.MustCompile(`(?i)(是指|指的是|定义为|意思是|means|refers to|defined as|is defined as)`)
	reSyntopicalVersus          = regexp.MustCompile(`(?i)\s+(?:versus|vs\.?)\s+`)
)

var syntopicalIssueProseMarkers = []string{
	"？", "?", "。", "如何", "怎么", "怎样", "为什么", "为何",
	"是否", "什么", "哪些", "哪个", "how ", "what ", "why ", "which ", "whether ",
}

var syntopicalIssueListSplitters = []string{
	"、", "，", ",", "；", ";", "\n", "/", "／",
	"以及", "还是", "与", "和", "及", "或",
}

func syntopicalIssuesFromQuestion(question string) []string {
	q := strings.TrimSpace(question)
	if q == "" {
		return nil
	}
	lowerQ := strings.ToLower(q)
	for _, marker := range syntopicalIssueProseMarkers {
		if strings.Contains(lowerQ, marker) {
			return []string{q}
		}
	}
	parts := reSyntopicalVersus.Split(q, -1)
	splitters := slices.Clone(syntopicalIssueListSplitters)
	sort.SliceStable(splitters, func(i, j int) bool {
		return utf8.RuneCountInString(splitters[i]) > utf8.RuneCountInString(splitters[j])
	})
	for _, splitter := range splitters {
		var next []string
		for _, part := range parts {
			pieces := strings.Split(part, splitter)
			if len(pieces) == 1 {
				next = append(next, part)
				continue
			}
			for _, piece := range pieces {
				if piece = strings.TrimSpace(piece); piece != "" {
					next = append(next, piece)
				}
			}
		}
		parts = next
	}
	var out []string
	seen := map[string]bool{}
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" || syntopicalIsStopTerm(strings.ToLower(p)) {
			continue
		}
		key := strings.ToLower(p)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, p)
	}
	if len(out) < 2 || len(out) > 8 {
		return []string{q}
	}
	for _, p := range out {
		n := utf8.RuneCountInString(p)
		if n < 1 || n > 16 {
			return []string{q}
		}
	}
	return out
}

var syntopicalCompositeSplitters = []string{
	"、", "，", ",", "；", ";", "。", "？", "?", "\n", "/", "／", "：",
	" versus ", " vs ", "以及", "还是", "与", "和", "及", "或",
}

var syntopicalStopTerms = map[string]bool{
	"吗": true, "呢": true, "吧": true, "啊": true, "呀": true, "么": true,
	"的": true, "之": true, "与": true, "和": true, "及": true, "或": true,
	"在": true, "是": true, "为": true, "了": true, "也": true, "就": true,
	"都": true, "而": true, "把": true, "被": true, "对": true, "于": true,
	"以": true, "等": true, "这": true, "那": true, "其": true, "该": true,
	"每": true, "各": true, "个": true, "者": true, "所": true, "地": true,
	"得": true, "着": true, "过": true, "以及": true, "还是": true,
	"是否": true, "什么": true, "如何": true, "为什么": true, "哪些": true,
	"哪个": true, "怎样": true, "怎么": true, "多少": true, "何时": true,
	"which": true, "what": true, "how": true, "why": true, "is": true,
	"are": true, "the": true, "a": true, "an": true, "of": true,
	"vs": true, "versus": true, "and": true, "or": true, "to": true,
	"in": true, "on": true, "for": true, "with": true, "by": true,
	"from": true, "as": true, "at": true, "be": true, "do": true,
	"does": true, "did": true, "it": true, "this": true, "that": true,
	"can": true, "should": true, "would": true, "could": true,
}

func syntopicalIsStopTerm(t string) bool {
	if t == "" {
		return true
	}
	if syntopicalStopTerms[t] {
		return true
	}
	r := []rune(t)
	if len(r) == 1 {
		return !unicode.IsLetter(r[0]) && !unicode.IsDigit(r[0])
	}
	return false
}

func syntopicalTermsForIssue(issue string, extra []string) []string {
	raw := []string{issue}
	for _, e := range extra {
		if strings.TrimSpace(e) != "" {
			raw = append(raw, e)
		}
	}
	// Split composite clauses progressively, longest separators first so
	// multi-character conjunctions (e.g. 以及) are not fragmented by shorter ones.
	splitters := slices.Clone(syntopicalCompositeSplitters)
	sort.SliceStable(splitters, func(i, j int) bool {
		return utf8.RuneCountInString(splitters[i]) > utf8.RuneCountInString(splitters[j])
	})
	parts := []string{issue}
	for _, splitter := range splitters {
		var next []string
		for _, part := range parts {
			pieces := strings.Split(part, splitter)
			if len(pieces) == 1 {
				next = append(next, part)
				continue
			}
			for _, piece := range pieces {
				if piece = strings.TrimSpace(piece); piece != "" {
					next = append(next, piece)
					raw = append(raw, piece)
				}
			}
		}
		parts = next
	}
	for _, part := range append([]string(nil), raw...) {
		for _, sub := range strings.Fields(part) {
			if utf8.RuneCountInString(sub) >= 2 {
				raw = append(raw, sub)
			}
		}
	}
	var terms []string
	seen := map[string]bool{}
	for _, t := range raw {
		t = strings.TrimSpace(strings.ToLower(t))
		if t == "" || utf8.RuneCountInString(t) < 1 || seen[t] {
			continue
		}
		if syntopicalIsStopTerm(t) {
			continue
		}
		seen[t] = true
		terms = append(terms, t)
	}
	// Prefer longer terms first so evidence mapping picks meaningful terms.
	sort.SliceStable(terms, func(i, j int) bool {
		if len(terms[i]) != len(terms[j]) {
			return len(terms[i]) > len(terms[j])
		}
		return terms[i] < terms[j]
	})
	return terms
}

func syntopicalExtractConditions(texts ...string) []string {
	seen := map[string]bool{}
	var out []string
	for _, text := range texts {
		text = strings.TrimSpace(text)
		if text == "" {
			continue
		}
		for _, clause := range regexp.MustCompile(`[，,。；;\n]`).Split(text, -1) {
			clause = strings.TrimSpace(clause)
			if clause == "" || !reSyntopicalConditionClause.MatchString(clause) {
				continue
			}
			if !seen[clause] {
				seen[clause] = true
				out = append(out, clause)
			}
		}
	}
	sort.Strings(out)
	return out
}

func syntopicalExtractDefinition(texts ...string) string {
	for _, text := range texts {
		loc := reSyntopicalDefinition.FindStringIndex(text)
		if loc == nil {
			continue
		}
		rest := strings.TrimSpace(text[loc[1]:])
		if rest == "" {
			continue
		}
		if cut := strings.IndexAny(rest, "。；;\n"); cut >= 0 {
			rest = strings.TrimSpace(rest[:cut])
		}
		if rest != "" {
			return rest
		}
	}
	return ""
}

func syntopicalMentionTerm(issue string, card model.SectionCard, issueTerms []string) string {
	best := ""
	lowerIssue := strings.ToLower(issue)
	for _, m := range card.Mentions {
		s := strings.TrimSpace(m.Surface)
		if s == "" {
			continue
		}
		ls := strings.ToLower(s)
		if strings.Contains(lowerIssue, ls) || strings.Contains(strings.ToLower(card.Summary), ls) {
			if utf8.RuneCountInString(s) > utf8.RuneCountInString(best) {
				best = s
			}
		}
		for _, cl := range card.Claims {
			if strings.Contains(strings.ToLower(cl.Proposition+" "+cl.EvidenceQuote), ls) {
				if utf8.RuneCountInString(s) > utf8.RuneCountInString(best) {
					best = s
				}
			}
		}
	}
	if best != "" {
		return best
	}
	for _, t := range issueTerms {
		if utf8.RuneCountInString(t) >= 2 {
			return t
		}
	}
	return strings.TrimSpace(issue)
}

func syntopicalStance(s model.AuthorStance) (string, int) {
	switch s {
	case model.StanceEndorse:
		return string(s), 1
	case model.StanceRefute, model.StanceIronic:
		return string(s), -1
	case "":
		return "", 0
	default:
		return string(s), 0
	}
}

func syntopicalTextMatches(text string, issueTerms []string) (string, bool) {
	hay := strings.ToLower(text)
	for _, term := range issueTerms {
		if term != "" && strings.Contains(hay, term) {
			return term, true
		}
	}
	return "", false
}

func syntopicalLoadBooks(ctx context.Context, e *Engine) ([]syntopicalBook, error) {
	type bookWithCards struct {
		book  model.Book
		cards []model.SectionCard
	}
	var books []model.Book
	if e.Meta != nil {
		if bs, err := safeMeta(func() ([]model.Book, error) { return e.Meta.ListBooks(ctx) }); err == nil {
			books = bs
		}
	}
	// Fallback: scan card files even if the metadata store is absent.
	cardByBook := map[string][]model.SectionCard{}
	cardDir := filepath.Dir(e.Lib.CardsPath(""))
	if entries, err := os.ReadDir(cardDir); err == nil {
		for _, entry := range entries {
			if entry.IsDir() || filepath.Ext(entry.Name()) != ".jsonl" {
				continue
			}
			cards, cErr := loadCards(filepath.Join(cardDir, entry.Name()))
			if cErr != nil {
				continue
			}
			for _, c := range cards {
				cardByBook[c.BookID] = append(cardByBook[c.BookID], c)
			}
		}
	}
	if len(books) == 0 {
		seen := map[string]bool{}
		for id := range cardByBook {
			if !seen[id] {
				seen[id] = true
				books = append(books, model.Book{BookID: id, ActiveRevID: ""})
			}
		}
		sort.Slice(books, func(i, j int) bool { return books[i].BookID < books[j].BookID })
	}
	out := make([]syntopicalBook, 0, len(books))
	for _, bk := range books {
		work := strings.TrimSpace(bk.WorkID)
		if e.Lib != nil {
			if c := e.effectiveBookClassification(bk); strings.TrimSpace(c.WorkID) != "" {
				work = strings.TrimSpace(c.WorkID)
			}
		}
		if work == "" {
			work = bk.BookID
		}
		var cards []model.SectionCard
		if loaded := cardByBook[bk.BookID]; len(loaded) > 0 {
			for _, c := range loaded {
				if bk.ActiveRevID == "" || c.RevisionID == "" || c.RevisionID == bk.ActiveRevID {
					cards = append(cards, c)
				}
			}
		} else if e.Meta != nil {
			// readCards filters active revisions; tolerate legacy card files.
			if loaded, err := e.readCards(ctx); err == nil {
				for _, c := range loaded {
					if c.BookID == bk.BookID {
						cards = append(cards, c)
					}
				}
			}
		}
		var units []model.EvidenceUnit
		if e.Meta != nil {
			us, err := safeMeta(func() ([]model.EvidenceUnit, error) {
				return e.Meta.ListUnitsByBook(ctx, bk.BookID)
			})
			if err != nil {
				return nil, fmt.Errorf("syntopical list units %s: %w", bk.BookID, err)
			}
			units = us
		}
		out = append(out, syntopicalBook{book: bk, work: work, cards: cards, units: units})
	}
	return out, nil
}

func syntopicalPolarityTextMatch(text string, stance model.AuthorStance) int {
	_, p := syntopicalStance(stance)
	if p != 0 {
		return p
	}
	lower := strings.ToLower(text)
	for _, neg := range []string{"不是", "并非", "不会", "不能", "不成立", "反对", "反驳", "相反", "not ", "no ", "never", "refute", "oppose"} {
		if strings.Contains(lower, neg) {
			return -1
		}
	}
	return 0
}

func syntopicalPositionsForIssue(issue string, issueTerms, extraTerms []string, books []syntopicalBook, meta interface {
	GetAnchor(context.Context, string) (*model.Anchor, error)
	GetBook(context.Context, string) (*model.Book, error)
}, ctx context.Context) []syntopicalPosition {
	allTerms := append(append([]string(nil), issueTerms...), extraTerms...)
	var positions []syntopicalPosition
	seen := map[string]bool{}
	add := func(bk syntopicalBook, pos syntopicalPosition, dedupKey string) {
		if dedupKey != "" && seen[dedupKey] {
			return
		}
		if dedupKey != "" {
			seen[dedupKey] = true
		}
		positions = append(positions, pos)
	}
	for _, bk := range books {
		title := bk.book.Title
		for _, card := range bk.cards {
			for _, cl := range card.Claims {
				text := strings.TrimSpace(cl.Proposition + "\n" + cl.EvidenceQuote)
				term, ok := syntopicalTextMatches(text, allTerms)
				if !ok {
					// Mentions on the card can connect a claim to the issue even
					// when the proposition paraphrases it.
					for _, m := range card.Mentions {
						if _, hit := syntopicalTextMatches(m.Surface, allTerms); hit && term == "" {
							term, ok = strings.ToLower(strings.TrimSpace(m.Surface)), true
						}
					}
				}
				if !ok {
					continue
				}
				original := syntopicalMentionTerm(issue, card, issueTerms)
				if original == "" {
					original = term
				}
				conds := syntopicalExtractConditions(cl.Proposition, cl.EvidenceQuote)
				definition := syntopicalExtractDefinition(cl.Proposition, cl.EvidenceQuote)
				scope := ""
				if definition != "" {
					scope = definition
				}
				anchorID := cl.AnchorID
				definitionAnchor := anchorID
				var anchor *model.Anchor
				if anchorID != "" && meta != nil {
					if a, err := safeMeta(func() (*model.Anchor, error) { return meta.GetAnchor(ctx, anchorID) }); err == nil {
						anchor = a
					}
				}
				revAt := card.CreatedAt
				if anchor != nil && !anchor.CreatedAt.IsZero() {
					revAt = anchor.CreatedAt
				}
				stance, polarity := syntopicalStance(cl.AuthorStance)
				if polarity == 0 {
					polarity = syntopicalPolarityTextMatch(cl.Proposition, cl.AuthorStance)
				}
				condKey := strings.Join(conds, "\x1f")
				senseKey := strings.ToLower(strings.TrimSpace(original))
				if definition != "" {
					senseKey = strings.ToLower(strings.TrimSpace(definition))
				}
				anchorIDs := []string{}
				if anchorID != "" {
					anchorIDs = append(anchorIDs, anchorID)
				}
				pos := syntopicalPosition{
					TranslationPosition: TranslationPosition{
						BookID: bk.book.BookID, BookTitle: title, WorkID: bk.work,
						RevisionID: firstNonEmptyString(card.RevisionID, bk.book.ActiveRevID),
						Language:   bk.book.Language, OriginalTerm: original,
						Definition: definition, DefinitionAnchorID: definitionAnchor,
						AnchorID: anchorID, AnchorIDs: anchorIDs, Scope: scope,
						Conditions: conds, Stance: stance, Proposition: cl.Proposition,
						EvidenceQuote: cl.EvidenceQuote, ClaimID: cl.ClaimID, CardID: card.CardID,
						SectionID: card.SectionID, RevisionTimestamp: revAt,
					},
					senseKey: senseKey, conditionKey: condKey,
					scopeKey: strings.ToLower(strings.TrimSpace(scope)),
					polarity: polarity, issueTerm: term, hasDefinition: definition != "",
				}
				key := strings.Join([]string{bk.book.BookID, pos.RevisionID, anchorID, cl.ClaimID, strings.ToLower(cl.Proposition)}, "\x1f")
				add(bk, pos, key)
			}
			if len(card.Claims) == 0 {
				text := card.Summary
				for _, m := range card.Mentions {
					text += " " + m.Surface
				}
				if term, ok := syntopicalTextMatches(text, allTerms); ok {
					original := syntopicalMentionTerm(issue, card, issueTerms)
					conds := syntopicalExtractConditions(card.Summary)
					definition := syntopicalExtractDefinition(card.Summary)
					senseKey := strings.ToLower(strings.TrimSpace(original))
					if definition != "" {
						senseKey = strings.ToLower(definition)
					}
					pos := syntopicalPosition{
						TranslationPosition: TranslationPosition{
							BookID: bk.book.BookID, BookTitle: title, WorkID: bk.work,
							RevisionID: firstNonEmptyString(card.RevisionID, bk.book.ActiveRevID),
							Language:   bk.book.Language, OriginalTerm: original, Definition: definition,
							Scope: definition, Conditions: conds, Proposition: card.Summary,
							CardID: card.CardID, SectionID: card.SectionID, RevisionTimestamp: card.CreatedAt,
						},
						senseKey: senseKey, conditionKey: strings.Join(conds, "\x1f"),
						scopeKey: strings.ToLower(definition), polarity: syntopicalPolarityTextMatch(card.Summary, ""), issueTerm: term,
					}
					add(bk, pos, strings.Join([]string{bk.book.BookID, pos.RevisionID, card.CardID, strings.ToLower(card.Summary)}, "\x1f"))
				}
			}
		}
		for _, unit := range bk.units {
			text := unit.Statement
			for _, q := range unit.Qualifiers {
				text += "\n" + q.Text
			}
			term, ok := syntopicalTextMatches(text, allTerms)
			if !ok {
				continue
			}
			var conds []string
			for _, q := range unit.Qualifiers {
				if t := strings.TrimSpace(q.Text); t != "" && !slices.Contains(conds, t) {
					conds = append(conds, t)
				}
			}
			conds = append(conds, syntopicalExtractConditions(unit.Statement)...)
			sort.Strings(conds)
			definition := syntopicalExtractDefinition(unit.Statement)
			anchorID := ""
			definitionAnchor := ""
			var anchorIDs []string
			for _, ev := range unit.Evidence {
				if ev.AnchorID != "" && !slices.Contains(anchorIDs, ev.AnchorID) {
					anchorIDs = append(anchorIDs, ev.AnchorID)
				}
				if ev.AnchorID != "" && anchorID == "" {
					anchorID = ev.AnchorID
				}
				if strings.EqualFold(ev.Role, "definition") && ev.AnchorID != "" && definitionAnchor == "" {
					definitionAnchor = ev.AnchorID
				}
			}
			if definitionAnchor == "" {
				definitionAnchor = anchorID
			}
			var anchor *model.Anchor
			if anchorID != "" && meta != nil {
				if a, err := safeMeta(func() (*model.Anchor, error) { return meta.GetAnchor(ctx, anchorID) }); err == nil {
					anchor = a
				}
			}
			revAt := unit.CreatedAt
			if anchor != nil && !anchor.CreatedAt.IsZero() {
				revAt = anchor.CreatedAt
			}
			stance, polarity := syntopicalStance(unit.Voice.AuthorStance)
			if polarity == 0 {
				polarity = syntopicalPolarityTextMatch(unit.Statement, unit.Voice.AuthorStance)
			}
			original := unit.Scope
			if original == "" {
				original = issue
			}
			senseKey := strings.ToLower(strings.TrimSpace(original))
			if definition != "" {
				senseKey = strings.ToLower(definition)
			}
			pos := syntopicalPosition{
				TranslationPosition: TranslationPosition{
					BookID: bk.book.BookID, BookTitle: title, WorkID: bk.work,
					RevisionID: firstNonEmptyString(unit.RevisionID, bk.book.ActiveRevID),
					Language:   bk.book.Language, Contributor: unit.Voice.Contributor,
					ContributorRole: unit.Voice.ContributorRole, OriginalTerm: original,
					Definition: definition, DefinitionAnchorID: definitionAnchor,
					AnchorID: anchorID, AnchorIDs: anchorIDs, Scope: unit.Scope,
					Conditions: conds, Stance: stance, Proposition: unit.Statement,
					UnitID: unit.ID, SectionID: unit.SectionID, RevisionTimestamp: revAt,
				},
				senseKey: senseKey, conditionKey: strings.Join(conds, "\x1f"),
				scopeKey: strings.ToLower(strings.TrimSpace(unit.Scope)),
				polarity: polarity, issueTerm: term, hasDefinition: definition != "",
			}
			key := strings.Join([]string{bk.book.BookID, pos.RevisionID, anchorID, unit.ID, strings.ToLower(unit.Statement)}, "\x1f")
			add(bk, pos, key)
		}
	}
	return positions
}

func syntopicalCellStatus(issue, workID string, positions []syntopicalPosition, ctx model.ScopeDisplayContext) (status, label, reason string, display model.ReaderDisplayBadge) {
	if len(positions) == 0 {
		s := model.FiveDimStatus{
			Coverage: model.CoverageAndChannelStatus{Parsed: true, Interpreted: true, Citable: false, LexicalIndexed: true},
		}
		display = model.SynthesizeReaderDisplay(s, ctx)
		if display.Label == "" {
			display = model.ReaderDisplayBadge{Group: SyntopicalStatusNotFound, Label: SyntopicalNotFoundLabel}
		}
		label = SyntopicalNotFoundLabel
		if !strings.Contains(display.Label, SyntopicalNotFoundLabel) {
			display = model.ReaderDisplayBadge{Group: SyntopicalStatusNotFound, Label: SyntopicalNotFoundLabel}
		}
		return SyntopicalStatusNotFound, label, SyntopicalNotFoundLabel, display
	}
	// Different definition/sense coordinates are incommensurable even when
	// the surface term is identical (homonym anti-merge).
	senseKeys := map[string]bool{}
	for _, p := range positions {
		senseKeys[p.senseKey] = true
	}
	if len(senseKeys) > 1 {
		return SyntopicalStatusIncommensurable, "不可通约（同词异义/定义不同）", "different_sense", model.SynthesizeReaderDisplay(model.FiveDimStatus{Anchor: model.AnchorActive, Support: model.SupportAndAttributionStatus{Status: "supported"}, Coverage: model.CoverageAndChannelStatus{Parsed: true, Interpreted: true, Citable: true}, Applicability: model.ApplicabilityAndComparabilityStatus{State: "incommensurable", Reason: "同词异义或定义不同"}}, ctx)
	}
	hasSupport, hasOppose := false, false
	conds := map[string]bool{}
	nonEmptyCond := false
	scopes := map[string]bool{}
	for _, p := range positions {
		switch {
		case p.polarity > 0:
			hasSupport = true
		case p.polarity < 0:
			hasOppose = true
		}
		conds[p.conditionKey] = true
		if p.conditionKey != "" {
			nonEmptyCond = true
		}
		if p.scopeKey != "" {
			scopes[p.scopeKey] = true
		}
	}
	if hasSupport && hasOppose {
		if len(conds) == 1 {
			if nonEmptyCond {
				return SyntopicalStatusConflict, "同一条件下结论相斥（冲突）", "same_sense_same_condition_conflict", model.SynthesizeReaderDisplay(model.FiveDimStatus{Anchor: model.AnchorActive, Support: model.SupportAndAttributionStatus{Status: "supported"}, Coverage: model.CoverageAndChannelStatus{Parsed: true, Interpreted: true, Citable: true}}, ctx)
			}
			return SyntopicalStatusConflict, "同一义项下结论相斥（冲突）", "same_sense_same_condition_conflict", model.SynthesizeReaderDisplay(model.FiveDimStatus{Anchor: model.AnchorActive, Support: model.SupportAndAttributionStatus{Status: "supported"}, Coverage: model.CoverageAndChannelStatus{Parsed: true, Interpreted: true, Citable: true}}, ctx)
		}
		if nonEmptyCond {
			return SyntopicalStatusConditional, "条件不同，结论差异按条件成立（非直接冲突）", "different_conditions", model.SynthesizeReaderDisplay(model.FiveDimStatus{Anchor: model.AnchorActive, Support: model.SupportAndAttributionStatus{Status: "supported"}, Coverage: model.CoverageAndChannelStatus{Parsed: true, Interpreted: true, Citable: true}, Applicability: model.ApplicabilityAndComparabilityStatus{State: "conditional", Reason: "条件/范围不同"}}, ctx)
		}
		return SyntopicalStatusIncommensurable, "范围或语境不同，不可通约", "different_scope", model.SynthesizeReaderDisplay(model.FiveDimStatus{Anchor: model.AnchorActive, Support: model.SupportAndAttributionStatus{Status: "supported"}, Coverage: model.CoverageAndChannelStatus{Parsed: true, Interpreted: true, Citable: true}, Applicability: model.ApplicabilityAndComparabilityStatus{State: "incommensurable", Reason: "范围或语境不同"}}, ctx)
	}
	if nonEmptyCond {
		return SyntopicalStatusConditional, "有条件支持（限定条件须保留）", "conditions_present", model.SynthesizeReaderDisplay(model.FiveDimStatus{Anchor: model.AnchorActive, Support: model.SupportAndAttributionStatus{Status: "supported"}, Coverage: model.CoverageAndChannelStatus{Parsed: true, Interpreted: true, Citable: true}}, ctx)
	}
	if len(scopes) > 1 {
		return SyntopicalStatusIncommensurable, "范围不同，不可通约", "different_scope", model.SynthesizeReaderDisplay(model.FiveDimStatus{Anchor: model.AnchorActive, Support: model.SupportAndAttributionStatus{Status: "supported"}, Coverage: model.CoverageAndChannelStatus{Parsed: true, Interpreted: true, Citable: true}, Applicability: model.ApplicabilityAndComparabilityStatus{State: "incommensurable", Reason: "范围不同"}}, ctx)
	}
	return SyntopicalStatusSupport, "证据支持", "supported", model.SynthesizeReaderDisplay(model.FiveDimStatus{Anchor: model.AnchorActive, Support: model.SupportAndAttributionStatus{Status: "supported"}, Coverage: model.CoverageAndChannelStatus{Parsed: true, Interpreted: true, Citable: true}}, ctx)
}

// SyntopicalMatrix builds an ephemeral question-triggered issues × work_id
// matrix. Same-work translations share one cell and drill down via
// Translations; neutral terms are derived only in memory.
func (e *Engine) SyntopicalMatrix(ctx context.Context, opts SyntopicalOptions) (*SyntopicalReport, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if e == nil || e.Lib == nil {
		return nil, errors.New("syntopical: library unavailable")
	}
	issues := make([]string, 0, len(opts.Issues)+1)
	for _, iss := range append([]string{opts.Issue}, opts.Issues...) {
		if iss = strings.TrimSpace(iss); iss != "" && !slices.Contains(issues, iss) {
			issues = append(issues, iss)
		}
	}
	if len(issues) == 0 {
		for _, t := range opts.Terms {
			if t = strings.TrimSpace(t); t != "" && !slices.Contains(issues, t) {
				issues = append(issues, t)
			}
		}
	}
	if len(issues) == 0 && strings.TrimSpace(opts.Question) != "" {
		issues = syntopicalIssuesFromQuestion(opts.Question)
	}
	if len(issues) == 0 {
		return nil, errors.New("syntopical: question or issues required")
	}
	books, err := syntopicalLoadBooks(ctx, e)
	if err != nil {
		return nil, err
	}
	// Resolve optional scope/books/work filters.
	allowedBooks := map[string]bool{}
	for _, id := range opts.BookIDs {
		if id = strings.TrimSpace(id); id != "" {
			allowedBooks[id] = true
		}
	}
	if !opts.Scope.IsEmpty() {
		if e.Meta == nil {
			return nil, errors.New("syntopical: metadata store unavailable for scope")
		}
		scopeIDs, sErr := safeMeta(func() ([]string, error) {
			return e.Meta.ResolveBookIDsByScope(ctx, model.NormalizeScope(opts.Scope))
		})
		if sErr != nil {
			return nil, fmt.Errorf("syntopical resolve scope: %w", sErr)
		}
		scopeSet := map[string]bool{}
		for _, id := range scopeIDs {
			scopeSet[id] = true
		}
		var scoped []syntopicalBook
		for _, bk := range books {
			if scopeSet[bk.book.BookID] {
				scoped = append(scoped, bk)
			}
		}
		books = scoped
	}
	var filteredBooks []syntopicalBook
	allowedWorks := map[string]bool{}
	for _, w := range opts.WorkIDs {
		if w = strings.TrimSpace(w); w != "" {
			allowedWorks[w] = true
		}
	}
	for _, bk := range books {
		if len(allowedBooks) > 0 && !allowedBooks[bk.book.BookID] {
			continue
		}
		if len(allowedWorks) > 0 && !allowedWorks[bk.work] {
			continue
		}
		filteredBooks = append(filteredBooks, bk)
	}
	books = filteredBooks
	// Build an ordered, deduplicated work registry.
	workSet := map[string]bool{}
	var works []string
	for _, bk := range books {
		if !workSet[bk.work] {
			workSet[bk.work] = true
			works = append(works, bk.work)
		}
	}
	totalWorks := len(works)
	if opts.MaxWorks > 0 && len(works) > opts.MaxWorks {
		works = works[:opts.MaxWorks]
		// MaxWorks caps the books that participate in position extraction so
		// visible cells and cell status are computed from the same set of works.
		visibleWorks := make(map[string]bool, len(works))
		for _, w := range works {
			visibleWorks[w] = true
		}
		visibleBooks := make([]syntopicalBook, 0, len(books))
		for _, bk := range books {
			if visibleWorks[bk.work] {
				visibleBooks = append(visibleBooks, bk)
			}
		}
		books = visibleBooks
	}
	scopeNoteText := ""
	if !opts.Scope.IsEmpty() {
		if raw, mErr := json.Marshal(model.NormalizeScope(opts.Scope)); mErr == nil {
			scopeNoteText = string(raw)
		}
	}
	scopeBooks := make([]string, 0, len(books))
	for _, bk := range books {
		scopeBooks = append(scopeBooks, bk.book.BookID)
	}
	report := &SyntopicalReport{
		Question:     strings.TrimSpace(opts.Question),
		ScopeBooks:   scopeBooks,
		TotalWorks:   totalWorks,
		OmittedWorks: totalWorks - len(works),
		Issues:       make([]SyntopicalIssue, 0, len(issues)),
		Matrix:       map[string]map[string]SyntopicalCell{},
		NeutralTerms: make([]NeutralTermMap, 0, len(issues)),
	}
	// Preserve caller supplied ephemeral neutral vocabulary if any.
	for _, nt := range opts.NeutralTerms {
		report.NeutralTerms = append(report.NeutralTerms, nt)
	}
	multiIssue := len(issues) > 1
	for _, issue := range issues {
		var extraTerms []string
		if !multiIssue {
			extraTerms = opts.Terms
		}
		issueTerms := syntopicalTermsForIssue(issue, extraTerms)
		positions := syntopicalPositionsForIssue(issue, issueTerms, extraTerms, books, e.Meta, ctx)
		row := SyntopicalIssue{Issue: issue, Terms: issueTerms, Cells: make([]SyntopicalCell, 0, len(works)), Works: map[string]SyntopicalCell{}}
		matrixRow := map[string]SyntopicalCell{}
		neutral := NeutralTermMap{NeutralTerm: issue, Term: issue, Issue: issue, Mappings: []NeutralTermMapping{}}
		for _, workID := range works {
			var workPositions []syntopicalPosition
			for _, p := range positions {
				if p.WorkID == workID {
					workPositions = append(workPositions, p)
				}
			}
			// Deterministic drill-down ordering: book, revision, anchor, claim.
			sort.SliceStable(workPositions, func(i, j int) bool {
				a, b := workPositions[i], workPositions[j]
				ka := strings.Join([]string{a.BookID, a.RevisionID, a.AnchorID, a.ClaimID, a.Proposition}, "\x1f")
				kb := strings.Join([]string{b.BookID, b.RevisionID, b.AnchorID, b.ClaimID, b.Proposition}, "\x1f")
				return ka < kb
			})
			translations := make([]TranslationPosition, 0, len(workPositions))
			bookIDs := []string{}
			anchorIDs := []string{}
			for _, p := range workPositions {
				translations = append(translations, p.TranslationPosition)
				if !slices.Contains(bookIDs, p.BookID) {
					bookIDs = append(bookIDs, p.BookID)
				}
				for _, id := range p.AnchorIDs {
					if !slices.Contains(anchorIDs, id) {
						anchorIDs = append(anchorIDs, id)
					}
				}
				if p.OriginalTerm != "" && !slices.Contains(neutral.OriginalTerms, p.OriginalTerm) {
					neutral.OriginalTerms = append(neutral.OriginalTerms, p.OriginalTerm)
				}
				neutral.Mappings = append(neutral.Mappings, NeutralTermMapping{
					NeutralTerm: issue, BookID: p.BookID, BookTitle: p.BookTitle, WorkID: workID,
					RevisionID: p.RevisionID, OriginalTerm: p.OriginalTerm,
					DefinitionAnchorID: p.DefinitionAnchorID, AnchorID: p.AnchorID,
					Scope: p.Scope, Conditions: append([]string(nil), p.Conditions...),
					Stance: p.Stance, RevisionTimestamp: p.RevisionTimestamp,
				})
			}
			sort.Strings(bookIDs)
			sort.Strings(anchorIDs)
			displayCtx := model.ScopeDisplayContext{
				Question: firstNonEmptyString(opts.Question, issue), Scope: scopeNoteText,
			}
			if len(workPositions) > 0 {
				displayCtx.RevisionID = workPositions[0].RevisionID
			}
			// A cell compares this work's position against all positions for the
			// issue: cross-work contradictions only become "conflict" when sense
			// and conditions match; homonyms stay incommensurable.
			statusPositions := workPositions
			if len(workPositions) > 0 {
				statusPositions = positions
			}
			status, label, reason, display := syntopicalCellStatus(issue, workID, statusPositions, displayCtx)
			if status == SyntopicalStatusConflict || status == SyntopicalStatusSupport || status == SyntopicalStatusConditional {
				display = model.ReaderDisplayBadge{Group: status, Label: label}
			}
			cell := SyntopicalCell{
				Issue: issue, WorkID: workID, Status: status, Label: label, Reason: reason,
				Display: display, ScopeNote: displayCtx, BookIDs: bookIDs, AnchorIDs: anchorIDs,
				Translations: translations,
			}
			row.Cells = append(row.Cells, cell)
			row.Works[workID] = cell
			matrixRow[workID] = cell
		}
		report.Issues = append(report.Issues, row)
		report.Matrix[issue] = matrixRow
		sort.Strings(neutral.OriginalTerms)
		report.NeutralTerms = append(report.NeutralTerms, neutral)
	}
	return report, nil
}

func syntopicalJSONReport(data []byte) (*SyntopicalReport, error) {
	var r SyntopicalReport
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, err
	}
	return &r, nil
}
