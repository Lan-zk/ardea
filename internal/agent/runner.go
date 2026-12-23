package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/Lan-zk/ardea/internal/anchor"
	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/llm"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/pipeline"
	"github.com/Lan-zk/ardea/internal/retrieval"
	"github.com/Lan-zk/ardea/internal/storage"
	"github.com/Lan-zk/ardea/internal/wiki"
	"github.com/Lan-zk/ardea/internal/workspace"
)

// Runner executes a Pi-style streaming, tool-driven research Q&A loop over an Ardea library.
type Runner struct {
	Lib      *library.Library
	Meta     storage.MetaStore
	Lexical  storage.LexicalIndex
	Vector   storage.VectorIndex
	Provider llm.ModelProvider
	Fallback *pipeline.Engine
	Verifier *PostAnswerVerifier
}

// NewRunner constructs a research agent runner bound to library storage and model provider.
func NewRunner(lib *library.Library, meta storage.MetaStore, lex storage.LexicalIndex, vec storage.VectorIndex, prov llm.ModelProvider, fallback *pipeline.Engine) *Runner {
	return &Runner{
		Lib:      lib,
		Meta:     meta,
		Lexical:  lex,
		Vector:   vec,
		Provider: prov,
		Fallback: fallback,
	}
}

func (r *Runner) resolveScope(ctx context.Context, req RunRequest) ([]string, bool, []string, []string, error) {
	reqBooks := make([]string, 0, len(req.BookIDs))
	seen := map[string]bool{}
	for _, id := range req.BookIDs {
		if id = strings.TrimSpace(id); id != "" && !seen[id] {
			seen[id] = true
			reqBooks = append(reqBooks, id)
		}
	}
	bookIDs := append([]string(nil), reqBooks...)
	restricted := len(bookIDs) > 0
	if !req.Scope.IsEmpty() {
		restricted = true
		if r.Meta == nil {
			return nil, false, nil, nil, errors.New("agent: metadata store unavailable for scope")
		}
		scopeIDs, err := r.Meta.ResolveBookIDsByScope(ctx, model.NormalizeScope(req.Scope))
		if err != nil {
			return nil, false, nil, nil, err
		}
		if len(bookIDs) == 0 {
			bookIDs = append([]string(nil), scopeIDs...)
		} else {
			allowed := make(map[string]bool, len(scopeIDs))
			for _, id := range scopeIDs {
				allowed[id] = true
			}
			var merged []string
			for _, id := range bookIDs {
				if allowed[id] {
					merged = append(merged, id)
				}
			}
			bookIDs = merged
		}
	}
	var explicitTargets, excludedTargets []string
	if len(reqBooks) >= 2 {
		effectiveSet := make(map[string]bool, len(bookIDs))
		for _, id := range bookIDs {
			effectiveSet[id] = true
		}
		for _, id := range reqBooks {
			if effectiveSet[id] {
				explicitTargets = append(explicitTargets, id)
			} else {
				excludedTargets = append(excludedTargets, id)
			}
		}
	}
	return bookIDs, restricted, explicitTargets, excludedTargets, nil
}

// Run executes the research conversation turn, emitting streaming events and enforcing
// strict grounding/citation whitelisting before returning.
func (r *Runner) Run(ctx context.Context, req RunRequest) (*RunResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	question := strings.TrimSpace(req.Question)
	if question == "" {
		return nil, errors.New("agent: empty question")
	}
	if r.Provider == nil {
		return nil, errors.New("agent requires a model provider")
	}
	emit := req.OnEvent
	if emit == nil {
		emit = func(Event) {}
	}
	emit(Event{Kind: EventTurnStart})

	bookIDs, restricted, explicitTargets, excludedTargets, err := r.resolveScope(ctx, req)
	if err != nil {
		return nil, err
	}
	if restricted && len(bookIDs) == 0 {
		ans := "当前限定范围内没有找到符合条件的书籍，请调整书库或标签筛选范围。"
		emit(Event{Kind: EventTextDelta, Delta: ans})
		res := &RunResult{Question: question, Answer: ans}
		emit(Event{Kind: EventTurnEnd, Result: res})
		return res, nil
	}
	maxWindow := req.MaxWindow
	if maxWindow <= 0 && r.Lib != nil {
		maxWindow = r.Lib.Config.Search.DefaultWindow
	}
	if maxWindow <= 0 {
		maxWindow = 1
	}

	modelName := strings.TrimSpace(req.Model)
	var temp float64
	if r.Lib != nil {
		if modelName == "" {
			modelName = r.Lib.Config.LLM.StrongModel
		}
		if modelName == "" {
			modelName = r.Lib.Config.LLM.FastModel
		}
		temp = r.Lib.Config.LLM.Temperature
	}

	if len(req.SelectedEvidence) > 0 {
		return r.runSelectedEvidence(ctx, question, req, bookIDs, restricted, maxWindow, modelName, temp, emit)
	}
	if !supportsStreaming(r.Provider) && r.Fallback != nil {
		return r.runFallbackQuery(ctx, question, req, bookIDs, emit)
	}

	maxSteps := req.MaxSteps
	if maxSteps <= 0 {
		maxSteps = 6
	}
	if maxSteps == 1 {
		if r.Fallback != nil {
			return r.runFallbackQuery(ctx, question, req, bookIDs, emit)
		}
		ans := "本轮步数上限不足以调用书库工具，无法据此确认原典内容。"
		emit(Event{Kind: EventTextDelta, Delta: ans})
		res := &RunResult{
			Question:      question,
			Answer:        ans,
			Model:         modelName,
			PartialReason: "未调用检索工具核验原典（零原典依据）",
		}
		emit(Event{Kind: EventTurnEnd, Result: res})
		return res, nil
	}
	maxToolCalls := req.MaxToolCalls
	if maxToolCalls <= 0 {
		maxToolCalls = 12
	}
	maxEvidenceRunes := req.MaxEvidenceRunes
	if maxEvidenceRunes <= 0 {
		maxEvidenceRunes = 24000
	}

	ledger := newTurnLedger(r.Lib, r.Meta, r.Lexical, r.Vector, r.Provider, bookIDs, restricted, maxWindow)
	sysPrompt, preOutOfScopeHints, err := r.systemPrompt(ctx, question, bookIDs, restricted, explicitTargets, excludedTargets)
	if err != nil {
		return nil, err
	}
	messages := make([]llm.Message, 0, 2+len(req.History))
	messages = append(messages, llm.Message{Role: "system", Content: sysPrompt})
	messages = append(messages, trimHistoryMessages(req.History)...)
	messages = append(messages, llm.Message{Role: "user", Content: question})

	tools := researchTools()
	var trace []workspace.AgentTraceStep
	var spentUSD float64
	var rawAnswer string
	var streamedRaw strings.Builder
	remindedNoTools := false
	toolCallsUsed := 0
	evidenceRunesUsed := 0
	budgetExhausted := false

	for step := 0; step < maxSteps; step++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		chatReq := llm.ChatRequest{
			Model:       modelName,
			Messages:    messages,
			Temperature: temp,
			MaxTokens:   4096,
			BypassCache: step > 0 || len(req.History) > 0,
		}
		if step < maxSteps-1 && !budgetExhausted && toolCallsUsed < maxToolCalls && evidenceRunesUsed < maxEvidenceRunes {
			chatReq.Tools = tools
		} else if len(trace) > 0 {
			chatReq.Tools = tools
			chatReq.ToolChoice = "none"
		}

		resp, callErr := r.streamStep(ctx, chatReq, func(delta string) {
			streamedRaw.WriteString(delta)
			emit(Event{Kind: EventTextDelta, Delta: delta})
		}, func() {
			streamedRaw.Reset()
			emit(Event{Kind: EventTextReset, Text: ""})
		})
		if callErr != nil {
			if step == 0 && r.Fallback != nil && isToolsUnsupportedError(callErr) {
				if streamedRaw.Len() > 0 {
					emit(Event{Kind: EventTextReset, Text: ""})
					streamedRaw.Reset()
				}
				return r.runFallbackQuery(ctx, question, req, bookIDs, emit)
			}
			return nil, callErr
		}
		spentUSD += resp.CostUSD
		if resp.Model != "" {
			modelName = resp.Model
		}
		if len(resp.ToolCalls) == 0 {
			if len(trace) == 0 && !remindedNoTools && step+1 < maxSteps-1 && !budgetExhausted && toolCallsUsed < maxToolCalls && evidenceRunesUsed < maxEvidenceRunes {
				remindedNoTools = true
				if streamedRaw.Len() > 0 {
					emit(Event{Kind: EventTextReset, Text: ""})
					streamedRaw.Reset()
				}
				messages = append(messages,
					llm.Message{Role: "assistant", Content: "[Draft withheld before tool verification]"},
					llm.Message{Role: "user", Content: "No library tools have been called yet in this turn. Use the available tools to verify the relevant books or wiki pages before answering."},
				)
				continue
			}
			rawAnswer = resp.Content
			break
		}

		if streamedRaw.Len() > 0 {
			emit(Event{Kind: EventTextReset, Text: ""})
			streamedRaw.Reset()
		}
		messages = append(messages, llm.Message{
			Role:      "assistant",
			Content:   resp.Content,
			ToolCalls: resp.ToolCalls,
		})
		for _, tc := range resp.ToolCalls {
			if toolCallsUsed >= maxToolCalls || evidenceRunesUsed >= maxEvidenceRunes {
				budgetExhausted = true
				out := "Skipped: evidence context budget reached for this turn. Answer from verified evidence gathered so far and note any unverified gaps."
				if toolCallsUsed >= maxToolCalls {
					out = "Skipped: tool-call budget reached for this turn. Answer from verified evidence gathered so far and note any unverified gaps."
				}
				messages = append(messages, llm.Message{
					Role:       "tool",
					ToolCallID: tc.ID,
					Name:       tc.Name,
					Content:    out,
				})
				continue
			}
			toolCallsUsed++
			emit(Event{Kind: EventToolStart, Tool: tc.Name})
			out, summary, tErr := ledger.executeTool(ctx, tc)
			if tErr != nil && ledger.fatalGateErr != nil {
				return nil, ledger.fatalGateErr
			}
			stepRec := workspace.AgentTraceStep{Tool: tc.Name, Summary: summary}
			if tErr != nil {
				stepRec.Error = tErr.Error()
				out = "工具执行失败：" + tErr.Error()
			}
			evidenceRunesUsed += utf8.RuneCountInString(out)
			if toolCallsUsed >= maxToolCalls || evidenceRunesUsed >= maxEvidenceRunes {
				budgetExhausted = true
			}
			trace = append(trace, stepRec)
			emit(Event{Kind: EventToolEnd, Tool: tc.Name, Summary: summary, Error: stepRec.Error})
			messages = append(messages, llm.Message{
				Role:       "tool",
				ToolCallID: tc.ID,
				Name:       tc.Name,
				Content:    out,
			})
		}
	}

	if strings.TrimSpace(rawAnswer) == "" {
		return nil, errors.New("agent: empty answer")
	}

	filled, citedQRefs, outHints := r.finalizeAnswer(ctx, rawAnswer, question, ledger, bookIDs, restricted)

	// Selective risk-triggered post-answer verification against ONLY evidence visible this turn.
	verifierDowngraded := false
	verifier := r.Verifier
	if verifier == nil && r.Provider != nil {
		verifier = NewPostAnswerVerifier(r.Lib, r.Meta, r.Provider)
		verifier.Model = modelName
		verifier.Temperature = temp
	}
	if verifier != nil {
		remainingTools := maxToolCalls - toolCallsUsed
		remainingRunes := maxEvidenceRunes - evidenceRunesUsed
		vRes, vErr := verifier.VerifyWithBudget(ctx, question, filled, ledger, VerificationBudget{
			RemainingToolCalls:     remainingTools,
			RemainingEvidenceRunes: remainingRunes,
			MaxWindow:              maxWindow,
		})
		if vErr != nil {
			if errors.Is(vErr, context.Canceled) || errors.Is(vErr, context.DeadlineExceeded) {
				return nil, vErr
			}
		} else if vRes != nil && vRes.Triggered {
			spentUSD += vRes.CostUSD
			if vRes.RereadCount > 0 {
				toolCallsUsed += vRes.RereadCount
				evidenceRunesUsed += vRes.RereadOutputSize
				trace = append(trace, workspace.AgentTraceStep{Tool: vRes.RereadTool, Summary: "post-answer bounded re-read"})
			}
			if vRes.Downgraded {
				verifierDowngraded = true
			}
			if vRes.Answer != "" && vRes.Answer != filled {
				filled = vRes.Answer
			}
		}
	}

	if len(outHints) == 0 && len(preOutOfScopeHints) > 0 {
		outHints = preOutOfScopeHints
	}
	var partialReasons []string
	if len(trace) == 0 && ledger.evidenceCount == 0 {
		partialReasons = append(partialReasons, "未调用检索工具核验原典（零原典依据）")
	}
	if budgetExhausted {
		partialReasons = append(partialReasons, "检索预算达到上限，部分线索未继续展开")
	}
	if len(explicitTargets) > 0 {
		missingBooks := ledger.missingReadBooks(explicitTargets)
		if len(missingBooks) > 0 {
			partialReasons = append(partialReasons, fmt.Sprintf("显式对照书目中仍有 %d 本未取得已读原典证据（%s）", len(missingBooks), strings.Join(missingBooks, ", ")))
			filled = strings.TrimRight(filled, "\n") + fmt.Sprintf("\n\n> **对照覆盖提示**：本次显式指定的对照书目中，以下书目未读取到有效原典证据：%s。\n", strings.Join(missingBooks, ", "))
		}
	}
	if len(excludedTargets) > 0 {
		partialReasons = append(partialReasons, fmt.Sprintf("部分显式指定书目已被当前筛选范围排除（%s）", strings.Join(excludedTargets, ", ")))
	}
	if verifierDowngraded {
		partialReasons = append(partialReasons, "回答后核验发现未获本轮可见原典证据支持的表述，已降级/隔离")
	}
	partialReason := strings.Join(partialReasons, "；")
	if filled != streamedRaw.String() {
		emit(Event{Kind: EventTextReset, Text: filled})
	}
	res := &RunResult{
		Question:        question,
		Answer:          filled,
		CitedAnchorIDs:  wiki.ExtractAnchorIDs(filled),
		QueryRefs:       citedQRefs,
		OutOfScopeHints: outHints,
		Trace:           trace,
		SpentUSD:        spentUSD,
		Model:           modelName,
		PartialReason:   partialReason,
	}
	emit(Event{Kind: EventTurnEnd, Result: res})
	return res, nil
}

func supportsStreaming(p llm.ModelProvider) bool {
	if p == nil {
		return false
	}
	if ss, ok := p.(interface{ SupportsStream() bool }); ok {
		return ss.SupportsStream()
	}
	_, ok := p.(llm.StreamProvider)
	return ok
}

func (r *Runner) streamStep(ctx context.Context, req llm.ChatRequest, onDelta func(string), onReset func()) (*llm.ChatResponse, error) {
	if sp, ok := r.Provider.(llm.StreamProvider); ok && supportsStreaming(r.Provider) {
		return sp.ChatStream(ctx, req, llm.StreamCallbacks{OnTextDelta: onDelta, OnTextReset: onReset})
	}
	resp, err := r.Provider.ChatText(ctx, req)
	if err != nil {
		return nil, err
	}
	if resp != nil && resp.Content != "" && onDelta != nil {
		onDelta(resp.Content)
	}
	return resp, nil
}

func defaultAgentPromptText() (string, error) {
	data, err := library.DefaultTemplate("schema/prompts/agent.md")
	if err != nil {
		return "", fmt.Errorf("agent: load default agent.md template: %w", err)
	}
	txt := strings.TrimSpace(string(data))
	if txt == "" {
		return "", errors.New("agent: default agent.md template is empty")
	}
	return txt, nil
}

func sanitizeInlineLabel(s string) string {
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\t", " ")
	return strings.TrimSpace(s)
}

func (r *Runner) systemPrompt(ctx context.Context, question string, bookIDs []string, restricted bool, explicitTargets, excludedTargets []string) (string, []string, error) {
	var b strings.Builder
	base := ""
	if r.Lib != nil {
		base = strings.TrimSpace(r.Lib.Prompts["agent.md"])
	}
	if base == "" {
		var err error
		base, err = defaultAgentPromptText()
		if err != nil {
			return "", nil, err
		}
	}
	b.WriteString(base)
	b.WriteByte('\n')

	if r.Meta != nil {
		if books, err := r.Meta.ListBooks(ctx); err == nil && len(books) > 0 {
			stats, _ := r.Meta.ListBookStats(ctx)
			wanted := map[string]bool{}
			for _, id := range bookIDs {
				wanted[id] = true
			}
			explicitSet := map[string]bool{}
			for _, id := range explicitTargets {
				explicitSet[id] = true
			}
			orderedBooks := make([]model.Book, 0, len(books))
			booksByID := make(map[string]model.Book, len(books))
			for _, bk := range books {
				booksByID[bk.BookID] = bk
				if restricted && !wanted[bk.BookID] {
					continue
				}
				if explicitSet[bk.BookID] {
					orderedBooks = append(orderedBooks, bk)
				}
			}
			for _, bk := range books {
				if restricted && !wanted[bk.BookID] {
					continue
				}
				if !explicitSet[bk.BookID] {
					orderedBooks = append(orderedBooks, bk)
				}
			}
			var covLines []string
			sawWorkID := false
			totalInScope := len(orderedBooks)
			for _, bk := range orderedBooks {
				if len(covLines) >= 20 {
					break
				}
				st := stats[bk.BookID]
				var ch string
				switch {
				case bk.IndexOnly:
					ch = "lexical only (index_only)"
				case st.CardCount == 0:
					ch = "lexical only (no cards)"
				case st.SectionCount > 0 && st.CardCount < st.SectionCount:
					ch = "partial semantic + full lexical"
				default:
					ch = "semantic + lexical"
				}
				secTotal := "未知"
				if st.SectionCount > 0 {
					secTotal = fmt.Sprintf("%d", st.SectionCount)
				}
				line := fmt.Sprintf("- 《%s》 book_id=%s", sanitizeInlineLabel(bk.Title), bk.BookID)
				if wid := strings.TrimSpace(bk.WorkID); wid != "" {
					sawWorkID = true
					line += " work_id=" + sanitizeInlineLabel(wid)
				}
				line += fmt.Sprintf(" | cards %d/%s | %s", st.CardCount, secTotal, ch)
				covLines = append(covLines, line)
			}
			if len(covLines) > 0 {
				scopeLabel := "full library"
				if restricted {
					scopeLabel = "filtered scope"
				}
				b.WriteString("\n## 检索覆盖范围（Coverage）\n")
				fmt.Fprintf(&b, "Scope: %s (%d books). Card extraction counts reflect indexing progress only—unextracted sections remain searchable in full text. Unfound items reflect only what was checked in this scope.\n", scopeLabel, totalInScope)
				b.WriteString(strings.Join(covLines, "\n"))
				b.WriteByte('\n')
				if sawWorkID {
					b.WriteString("Books sharing the same non-empty work_id are editions/translations of the same work: compare editions, and count them as one independent source.\n")
				}
				if totalInScope > len(covLines) {
					fmt.Fprintf(&b, "(%d more books omitted; call list_books for the full catalog.)\n", totalInScope-len(covLines))
				}
			}
			if len(explicitTargets)+len(excludedTargets) >= 2 {
				if len(explicitTargets) > 0 {
					var labels []string
					for _, id := range explicitTargets {
						if bk, ok := booksByID[id]; ok {
							labels = append(labels, fmt.Sprintf("《%s》(%s)", sanitizeInlineLabel(bk.Title), id))
						} else {
							labels = append(labels, id)
						}
					}
					fmt.Fprintf(&b, "Explicit target books: %s — if comparing these books, verify relevant primary passages for each and reserve judgment on any without evidence.\n", strings.Join(labels, ", "))
				}
				if len(excludedTargets) > 0 {
					var labels []string
					for _, id := range excludedTargets {
						if bk, ok := booksByID[id]; ok {
							labels = append(labels, fmt.Sprintf("《%s》(%s)", sanitizeInlineLabel(bk.Title), id))
						} else {
							labels = append(labels, id)
						}
					}
					fmt.Fprintf(&b, "Excluded by active scope filters: %s.\n", strings.Join(labels, ", "))
				}
			}
		}
	}

	if r.Lib != nil {
		if pages, err := pipeline.ListWikiPages(r.Lib); err == nil && len(pages) > 0 {
			qTerms := retrieval.ExtractUnicodeTerms(question)
			wanted := map[string]bool{}
			for _, id := range bookIDs {
				wanted[id] = true
			}
			var wikiHints []string
			for _, p := range pages {
				if strings.HasSuffix(p.RelPath, "index.md") || strings.HasSuffix(p.RelPath, "log.md") {
					continue
				}
				if restricted && (p.Frontmatter.PageType != "source" || !wanted[p.Slug]) {
					continue
				}
				hay := strings.ToLower(p.Slug + " " + p.Frontmatter.Title + " " + p.Body)
				matched := false
				for _, t := range qTerms {
					if strings.Contains(hay, t) {
						matched = true
						break
					}
				}
				if matched {
					wikiHints = append(wikiHints, fmt.Sprintf("- [[%s]] %s (type=%s)", p.Slug, sanitizeInlineLabel(p.Frontmatter.Title), p.Frontmatter.PageType))
					if len(wikiHints) >= 5 {
						break
					}
				}
			}
			if len(wikiHints) > 0 {
				b.WriteString("\n## Wiki 入口\n")
				b.WriteString(strings.Join(wikiHints, "\n"))
				b.WriteByte('\n')
			}
		}
	}

	var preOutHints []string
	if restricted && r.Lexical != nil && r.Meta != nil && len(bookIDs) > 0 {
		inHits, errIn := r.Lexical.Search(ctx, storage.SearchQuery{Query: question, BookIDs: bookIDs, Limit: 2})
		if errIn == nil && len(inHits) == 0 {
			if allHits, errAll := r.Lexical.Search(ctx, storage.SearchQuery{Query: question, Limit: 8}); errAll == nil {
				wanted := map[string]bool{}
				for _, id := range bookIDs {
					wanted[id] = true
				}
				seen := map[string]bool{}
				for _, h := range allHits {
					if wanted[h.BookID] || seen[h.BookID] {
						continue
					}
					seen[h.BookID] = true
					preOutHints = append(preOutHints, fmt.Sprintf("全库范围外命中：《%s》(%s)", h.BookTitle, h.BookID))
				}
			}
			if len(preOutHints) > 0 {
				b.WriteString("\n## Out-of-Scope Clue\nInitial lexical probe found matches outside the current filter scope; distinguish scope absence from library-wide absence.\n")
			}
		}
	}

	return b.String(), preOutHints, nil
}

var reFootnoteDefBlock = regexp.MustCompile(`(?m)^\[\^[\w-]+\]:[^\n]*(?:\n    [^\n]*)*(?:\n|$)`)

func trimHistoryMessages(history []HistoryTurn) []llm.Message {
	if len(history) == 0 {
		return nil
	}
	start := 0
	if len(history) > 6 {
		start = len(history) - 6
	}
	var out []llm.Message
	totalRunes := 0
	for i := len(history) - 1; i >= start; i-- {
		h := history[i]
		role := strings.ToLower(strings.TrimSpace(h.Role))
		if role != "user" && role != "assistant" {
			continue
		}
		txt := strings.TrimSpace(reFootnoteDefBlock.ReplaceAllString(h.Content, ""))
		if txt == "" {
			continue
		}
		runes := []rune(txt)
		if len(runes) > 1500 {
			txt = string(runes[:1500]) + "..."
		}
		if totalRunes+len([]rune(txt)) > 6000 && len(out) > 0 {
			break
		}
		totalRunes += len([]rune(txt))
		out = append(out, llm.Message{Role: role, Content: txt})
	}
	// Reverse back to chronological order.
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

func (r *Runner) finalizeAnswer(ctx context.Context, rawAnswer, question string, ledger *turnLedger, bookIDs []string, restricted bool) (string, []workspace.QueryRef, []string) {
	ledger.mu.Lock()
	allowed := make(map[string]bool, len(ledger.allowedAnchors))
	for k, v := range ledger.allowedAnchors {
		allowed[k] = v
	}
	qrefs := make(map[string]workspace.QueryRef, len(ledger.ephemeralQRefs))
	for k, v := range ledger.ephemeralQRefs {
		qrefs[k] = v
	}
	titles := make(map[string]string, len(ledger.qrefTitles))
	for k, v := range ledger.qrefTitles {
		titles[k] = v
	}
	evCount := ledger.evidenceCount
	ledger.mu.Unlock()

	liveAllowed := make(map[string]bool, len(allowed))
	if r.Meta != nil {
		for id, ok := range allowed {
			if !ok {
				continue
			}
			a, err := r.Meta.GetAnchor(ctx, id)
			if err != nil || a == nil || a.Status != model.AnchorActive {
				continue
			}
			if restricted && !ledger.inScopeBook(a.BookID) {
				continue
			}
			liveAllowed[id] = true
		}
	}

	normalized := anchor.NormalizeCitationTags(rawAnswer)
	content := pipeline.QuarantineInvalidAnchors(normalized, liveAllowed)
	content = pipeline.QuarantineInvalidQRefs(content, qrefs)

	filled, _, err := anchor.BackfillMarkdown(content, func(id string) (*model.Anchor, *model.Book, error) {
		if !liveAllowed[id] || r.Meta == nil {
			return nil, nil, fmt.Errorf("unauthorized citation %s", id)
		}
		a, err := r.Meta.GetAnchor(ctx, id)
		if err != nil || a == nil || a.Status != model.AnchorActive {
			return nil, nil, fmt.Errorf("inactive citation %s", id)
		}
		if restricted && !ledger.inScopeBook(a.BookID) {
			return nil, nil, fmt.Errorf("out-of-scope book citation %s", id)
		}
		bk, err := r.Meta.GetBook(ctx, a.BookID)
		return a, bk, err
	})
	if err != nil {
		filled = pipeline.QuarantineInvalidAnchors(content, map[string]bool{})
	}
	filled, citedQRefs := pipeline.FinalizeQRefsVerified(ctx, r.Meta, filled, qrefs, titles)

	var outHints []string
	if restricted && evCount == 0 && r.Meta != nil && r.Lexical != nil {
		if hits, lErr := r.Lexical.Search(ctx, storage.SearchQuery{Query: question, Limit: 8}); lErr == nil {
			seen := map[string]bool{}
			for _, h := range hits {
				if ledger.inScopeBook(h.BookID) || seen[h.BookID] {
					continue
				}
				seen[h.BookID] = true
				outHints = append(outHints, fmt.Sprintf("全库范围外命中：《%s》(%s)", h.BookTitle, h.BookID))
			}
		}
	}
	return filled, citedQRefs, outHints
}

func (r *Runner) runSelectedEvidence(ctx context.Context, question string, req RunRequest, bookIDs []string, restricted bool, window int, modelName string, temp float64, emit func(Event)) (*RunResult, error) {
	wantedBooks := map[string]bool{}
	for _, id := range bookIDs {
		wantedBooks[id] = true
	}
	verified := map[string]workspace.QueryRef{}
	titles := map[string]string{}
	var ctxBuf strings.Builder
	var itemsBuf strings.Builder
	ctxBuf.WriteString("## 用户指定证据片段（Selected Evidence Only）\n")
	verifiedCount := 0
	for _, ref := range req.SelectedEvidence {
		if r.Meta == nil || strings.TrimSpace(ref.BlockID) == "" {
			continue
		}
		w, err := r.Meta.GetAttributionWindow(ctx, ref.BlockID, window)
		if err != nil || w == nil {
			continue
		}
		if restricted && !wantedBooks[w.Book.BookID] {
			continue
		}
		norm := ref
		if norm.BookID == "" {
			norm.BookID = w.Book.BookID
		}
		if norm.RevisionID == "" {
			norm.RevisionID = w.Book.ActiveRevID
		}
		if strings.TrimSpace(norm.Exact) == "" {
			norm.Exact = w.Target.RawText
			norm.RawStart = 0
			norm.RawEnd = len(w.Target.RawText)
		} else if norm.RawStart == 0 && norm.RawEnd == 0 && strings.Count(w.Target.RawText, norm.Exact) == 1 {
			if idx := strings.Index(w.Target.RawText, norm.Exact); idx >= 0 {
				norm.RawStart = idx
				norm.RawEnd = idx + len(norm.Exact)
			}
		}
		st, _, vErr := storage.VerifyQueryRefSpan(ctx, r.Meta, norm.BookID, norm.RevisionID, norm.BlockID, norm.Exact, norm.RawStart, norm.RawEnd)
		if vErr != nil || st != "active" {
			continue
		}
		if len(norm.SectionPath) == 0 {
			norm.SectionPath = append([]string(nil), w.Section.HeadingPath...)
		}
		if norm.PageLabel == "" {
			norm.PageLabel = w.Target.PageLabel
		}
		if strings.TrimSpace(norm.QRefID) == "" {
			norm.QRefID = pipeline.MakeQRefID(norm.BookID, norm.BlockID, norm.RawStart, norm.RawEnd)
		}
		verified[norm.QRefID] = norm
		titles[norm.QRefID] = w.Book.Title
		verifiedCount++

		fmt.Fprintf(&itemsBuf, "\n### 证据 [^%s] | 《%s》 — %s（%s）\n", norm.QRefID, w.Book.Title, strings.Join(norm.SectionPath, " / "), pipeline.FormatSectionAttribution(w.Section))
		if norm.PageLabel != "" {
			fmt.Fprintf(&itemsBuf, "页码：%s\n", norm.PageLabel)
		}
		fmt.Fprintf(&itemsBuf, "引用原文：%q\n", norm.Exact)
		for _, blk := range w.Before {
			blkSec := w.SectionFor(blk)
			if blkSec.SectionID != "" && blkSec.SectionID != w.Section.SectionID {
				fmt.Fprintf(&itemsBuf, "前文[跨节归属 %s]：%s\n", pipeline.FormatSectionAttribution(blkSec), blk.RawText)
			} else {
				fmt.Fprintf(&itemsBuf, "前文：%s\n", blk.RawText)
			}
		}
		fmt.Fprintf(&itemsBuf, "所在段：%s\n", w.Target.RawText)
		for _, blk := range w.After {
			blkSec := w.SectionFor(blk)
			if blkSec.SectionID != "" && blkSec.SectionID != w.Section.SectionID {
				fmt.Fprintf(&itemsBuf, "后文[跨节归属 %s]：%s\n", pipeline.FormatSectionAttribution(blkSec), blk.RawText)
			} else {
				fmt.Fprintf(&itemsBuf, "后文：%s\n", blk.RawText)
			}
		}
		for _, blk := range w.Footnotes {
			fnSec := w.SectionFor(blk)
			fmt.Fprintf(&itemsBuf, "脚注（独立作者未确认，关联节 %s）：%s\n", pipeline.FormatSectionAttribution(fnSec), blk.RawText)
		}
	}
	if verifiedCount == 0 {
		ans := "当前所选证据未能通过原典逐字核验或不在当前限定范围内，因此无法基于这些片段作答。"
		emit(Event{Kind: EventTextDelta, Delta: ans})
		res := &RunResult{Question: question, Answer: ans, Model: modelName}
		emit(Event{Kind: EventTurnEnd, Result: res})
		return res, nil
	}
	if verifiedCount < len(req.SelectedEvidence) {
		fmt.Fprintf(&ctxBuf, "Verified selected excerpts available: %d/%d\n", verifiedCount, len(req.SelectedEvidence))
	}
	ctxBuf.WriteString(itemsBuf.String())

	messages := make([]llm.Message, 0, 2+len(req.History))
	messages = append(messages, llm.Message{
		Role:    "system",
		Content: pipeline.SelectedEvidenceSystemPrompt,
	})
	messages = append(messages, trimHistoryMessages(req.History)...)
	messages = append(messages, llm.Message{
		Role:    "user",
		Content: fmt.Sprintf("Question: %s\n\n%s", question, ctxBuf.String()),
	})

	var streamed strings.Builder
	resp, err := r.streamStep(ctx, llm.ChatRequest{
		Model:       modelName,
		Messages:    messages,
		Temperature: temp,
		MaxTokens:   4096,
		BypassCache: len(req.History) > 0,
	}, func(delta string) {
		streamed.WriteString(delta)
		emit(Event{Kind: EventTextDelta, Delta: delta})
	}, func() {
		streamed.Reset()
		emit(Event{Kind: EventTextReset, Text: ""})
	})
	if err != nil {
		return nil, err
	}
	if resp == nil || strings.TrimSpace(resp.Content) == "" {
		return nil, errors.New("agent: empty answer")
	}
	normalized := anchor.NormalizeCitationTags(resp.Content)
	content := pipeline.QuarantineInvalidAnchors(normalized, map[string]bool{})
	content = pipeline.QuarantineInvalidQRefs(content, verified)
	filled, citedQRefs := pipeline.FinalizeQRefsVerified(ctx, r.Meta, content, verified, titles)
	if filled != streamed.String() {
		emit(Event{Kind: EventTextReset, Text: filled})
	}
	if resp.Model != "" {
		modelName = resp.Model
	}
	res := &RunResult{
		Question:  question,
		Answer:    filled,
		QueryRefs: citedQRefs,
		SpentUSD:  resp.CostUSD,
		Model:     modelName,
	}
	emit(Event{Kind: EventTurnEnd, Result: res})
	return res, nil
}

func (r *Runner) runFallbackQuery(ctx context.Context, question string, req RunRequest, bookIDs []string, emit func(Event)) (*RunResult, error) {
	qRes, err := r.Fallback.Query(ctx, pipeline.QueryOptions{
		Question:  question,
		BookIDs:   bookIDs,
		Scope:     req.Scope,
		MaxWindow: req.MaxWindow,
		Model:     req.Model,
	})
	if err != nil {
		return nil, err
	}
	emit(Event{Kind: EventTextDelta, Delta: qRes.Answer})
	res := &RunResult{
		Question:        qRes.Question,
		Answer:          qRes.Answer,
		CitedAnchorIDs:  qRes.CitedAnchorIDs,
		QueryRefs:       qRes.QueryRefs,
		OutOfScopeHints: qRes.OutOfScopeHints,
		SpentUSD:        qRes.SpentUSD,
		Model:           req.Model,
	}
	emit(Event{Kind: EventTurnEnd, Result: res})
	return res, nil
}

func isToolsUnsupportedError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return (strings.Contains(msg, "tool") || strings.Contains(msg, "function")) &&
		(strings.Contains(msg, "unsupported") || strings.Contains(msg, "not support") || strings.Contains(msg, "invalid") || strings.Contains(msg, "unknown"))
}

var _ = os.ErrNotExist
