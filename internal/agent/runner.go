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

func (r *Runner) resolveScope(ctx context.Context, req RunRequest) ([]string, bool, error) {
	bookIDs := make([]string, 0, len(req.BookIDs))
	seen := map[string]bool{}
	for _, id := range req.BookIDs {
		if id = strings.TrimSpace(id); id != "" && !seen[id] {
			seen[id] = true
			bookIDs = append(bookIDs, id)
		}
	}
	restricted := len(bookIDs) > 0
	if !req.Scope.IsEmpty() {
		restricted = true
		if r.Meta == nil {
			return nil, false, errors.New("agent: metadata store unavailable for scope")
		}
		scopeIDs, err := r.Meta.ResolveBookIDsByScope(ctx, model.NormalizeScope(req.Scope))
		if err != nil {
			return nil, false, err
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
	return bookIDs, restricted, nil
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

	bookIDs, restricted, err := r.resolveScope(ctx, req)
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
	if _, ok := r.Provider.(llm.StreamProvider); !ok && r.Fallback != nil {
		return r.runFallbackQuery(ctx, question, req, bookIDs, emit)
	}

	maxSteps := req.MaxSteps
	if maxSteps <= 0 {
		maxSteps = 6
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
	sysPrompt := r.systemPrompt(restricted, len(bookIDs))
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
		}

		resp, callErr := r.streamStep(ctx, chatReq, func(delta string) {
			streamedRaw.WriteString(delta)
			emit(Event{Kind: EventTextDelta, Delta: delta})
		})
		if callErr != nil {
			if step == 0 && r.Fallback != nil && isToolsUnsupportedError(callErr) {
				return r.runFallbackQuery(ctx, question, req, bookIDs, emit)
			}
			return nil, callErr
		}
		spentUSD += resp.CostUSD
		if resp.Model != "" {
			modelName = resp.Model
		}
		if len(resp.ToolCalls) == 0 {
			if len(trace) == 0 && len(req.History) == 0 && !remindedNoTools && step < maxSteps-1 {
				remindedNoTools = true
				if streamedRaw.Len() > 0 {
					emit(Event{Kind: EventTextReset, Text: ""})
					streamedRaw.Reset()
				}
				messages = append(messages,
					llm.Message{Role: "assistant", Content: resp.Content},
					llm.Message{Role: "user", Content: "请先调用检索或精读工具查证原典后再作答；若库中确无相关书籍或证据不足，请先通过工具确认后再明确说明缺口。"},
				)
				continue
			}
			rawAnswer = resp.Content
			break
		}

		messages = append(messages, llm.Message{
			Role:      "assistant",
			Content:   resp.Content,
			ToolCalls: resp.ToolCalls,
		})
		for _, tc := range resp.ToolCalls {
			if toolCallsUsed >= maxToolCalls || evidenceRunesUsed >= maxEvidenceRunes {
				budgetExhausted = true
				out := "工具调用或证据上下文预算已达上限，请基于已读原典证据作答并明确说明未核实缺口。"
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
		if streamedRaw.Len() > 0 {
			emit(Event{Kind: EventTextReset, Text: ""})
		}
		streamedRaw.Reset()
	}

	if strings.TrimSpace(rawAnswer) == "" {
		return nil, errors.New("agent: empty answer")
	}

	filled, citedQRefs, outHints := r.finalizeAnswer(ctx, rawAnswer, question, ledger, bookIDs, restricted)
	var partialReasons []string
	if len(trace) == 0 && ledger.evidenceCount == 0 && len(req.History) == 0 {
		partialReasons = append(partialReasons, "未调用检索工具核验原典（零原典依据）")
	}
	if budgetExhausted {
		partialReasons = append(partialReasons, "检索预算达到上限，部分线索未继续展开")
	}
	if len(req.BookIDs) >= 2 {
		missingBooks := ledger.missingReadBooks(req.BookIDs)
		if len(missingBooks) > 0 {
			partialReasons = append(partialReasons, fmt.Sprintf("显式对照书目中仍有 %d 本未取得已读原典证据（%s）", len(missingBooks), strings.Join(missingBooks, ", ")))
			filled = strings.TrimRight(filled, "\n") + fmt.Sprintf("\n\n> **对照覆盖提示**：本次显式指定的对照书目中，以下书目未读取到有效原典证据，暂不对其立场作推断：%s。\n", strings.Join(missingBooks, ", "))
		}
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

func (r *Runner) streamStep(ctx context.Context, req llm.ChatRequest, onDelta func(string)) (*llm.ChatResponse, error) {
	if sp, ok := r.Provider.(llm.StreamProvider); ok {
		return sp.ChatStream(ctx, req, llm.StreamCallbacks{OnTextDelta: onDelta})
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

func (r *Runner) systemPrompt(restricted bool, bookCount int) string {
	var b strings.Builder
	b.WriteString("你是 Ardea 原典编研助手，通过工具自主检索、精读并核验个人书库原典后作答。\n")
	b.WriteString("核心规则：\n")
	b.WriteString("1. 先使用工具查证（list_books / search_passages / read_section / get_attribution_window / read_wiki / list_claims），严禁凭记忆编造书名、观点或引文。\n")
	b.WriteString("2. 缺口追踪与证据重估：每轮检索前后在心中显式盘点「待核关系 / 已读依据 / 反证或限定 / 仍缺书目与线索」；若后读到的段落（如反驳或转折段）推翻或限定了先前的理解，必须重新修正早期段落的论证角色，并保留原始出处与修正依据。\n")
	b.WriteString("3. 多词交错与短语检索：当需要追查多个专名、术语、著作名或原语词形时，可在 search_passages 中使用 `terms`（逐词独立检索并轮询交错，配合 `exclude_read=true` 避免重复）或 `exact_phrase=true`。\n")
	b.WriteString("4. 每条关键事实陈述必须附带工具返回的真实引用标记 `[^a_xxxx]` 或 `[^qref_xxxx]`；不要编造未在工具输出中出现过的引用 ID，也不要自己伪造文末脚注定义。\n")
	b.WriteString("5. 显式区分原典正文（body）与副文本/译者序（front_paratext / contributor）、同源多译本（work_id）与独立著作、跨书归纳与当前藏书空白；若工具返回了只读线索提示，需自行判断是否值得主动检索核实。\n")
	if restricted {
		fmt.Fprintf(&b, "6. 当前已限定检索范围（%d 本书）；若范围内证据不足，请明确区分“当前筛选范围内未见充分依据”与“全库空白”。\n", bookCount)
	}
	return b.String()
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

		fmt.Fprintf(&ctxBuf, "\n### 证据 [^%s] | 《%s》 — %s（%s）\n", norm.QRefID, w.Book.Title, strings.Join(norm.SectionPath, " / "), pipeline.FormatSectionAttribution(w.Section))
		if norm.PageLabel != "" {
			fmt.Fprintf(&ctxBuf, "页码：%s\n", norm.PageLabel)
		}
		fmt.Fprintf(&ctxBuf, "引用原文：%q\n", norm.Exact)
		for _, blk := range w.Before {
			blkSec := w.SectionFor(blk)
			if blkSec.SectionID != "" && blkSec.SectionID != w.Section.SectionID {
				fmt.Fprintf(&ctxBuf, "前文[跨节归属 %s]：%s\n", pipeline.FormatSectionAttribution(blkSec), blk.RawText)
			} else {
				fmt.Fprintf(&ctxBuf, "前文：%s\n", blk.RawText)
			}
		}
		fmt.Fprintf(&ctxBuf, "所在段：%s\n", w.Target.RawText)
		for _, blk := range w.After {
			blkSec := w.SectionFor(blk)
			if blkSec.SectionID != "" && blkSec.SectionID != w.Section.SectionID {
				fmt.Fprintf(&ctxBuf, "后文[跨节归属 %s]：%s\n", pipeline.FormatSectionAttribution(blkSec), blk.RawText)
			} else {
				fmt.Fprintf(&ctxBuf, "后文：%s\n", blk.RawText)
			}
		}
		for _, blk := range w.Footnotes {
			fnSec := w.SectionFor(blk)
			fmt.Fprintf(&ctxBuf, "脚注（独立作者未确认，关联节 %s）：%s\n", pipeline.FormatSectionAttribution(fnSec), blk.RawText)
		}
	}
	if verifiedCount == 0 {
		ans := "当前所选证据未能通过原典逐字核验或不在当前限定范围内，因此无法基于这些片段作答。"
		emit(Event{Kind: EventTextDelta, Delta: ans})
		res := &RunResult{Question: question, Answer: ans, Model: modelName}
		emit(Event{Kind: EventTurnEnd, Result: res})
		return res, nil
	}

	messages := make([]llm.Message, 0, 2+len(req.History))
	messages = append(messages, llm.Message{
		Role:    "system",
		Content: "你是 Ardea 证据限定问答助手。严禁引入未提供的全库知识或脑补；仅基于用户指定的证据片段作答，若证据不足以回答，必须明确指出缺口。引用必须使用 [^qref_...] 标记，不要自己编写脚注定义。",
	})
	messages = append(messages, trimHistoryMessages(req.History)...)
	messages = append(messages, llm.Message{
		Role:    "user",
		Content: fmt.Sprintf("问题：%s\n\n%s", question, ctxBuf.String()),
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
	return strings.Contains(msg, "http 400") ||
		strings.Contains(msg, "http 422") ||
		(strings.Contains(msg, "tool") && (strings.Contains(msg, "unsupported") || strings.Contains(msg, "not support") || strings.Contains(msg, "invalid") || strings.Contains(msg, "unknown")))
}

var _ = os.ErrNotExist
