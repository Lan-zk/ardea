package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/llm"
	"github.com/Lan-zk/ardea/internal/storage"
)

// ClaimVerdict is the structured post-answer verdict for one claim sentence.
type ClaimVerdict string

const (
	VerdictSupported    ClaimVerdict = "supported"
	VerdictContradicted ClaimVerdict = "contradicted"
	VerdictInsufficient ClaimVerdict = "insufficient"
)

// EvidenceScope lists the ONLY visible evidence references that grounded a verdict.
type EvidenceScope struct {
	Refs       []string `json:"refs,omitempty"`
	BookIDs    []string `json:"book_ids,omitempty"`
	SectionIDs []string `json:"section_ids,omitempty"`
	BlockIDs   []string `json:"block_ids,omitempty"`
	AnchorIDs  []string `json:"anchor_ids,omitempty"`
}

// ClaimCheck is one sentence-level verification result against visible evidence.
type ClaimCheck struct {
	Index         int           `json:"index"`
	Claim         string        `json:"claim"`
	Verdict       ClaimVerdict  `json:"verdict"`
	EvidenceScope EvidenceScope `json:"evidence_scope"`
	Note          string        `json:"note,omitempty"`
	rule          string
}

// VisibleEvidence is a snapshot of evidence actually rendered to the model this turn.
type VisibleEvidence struct {
	Ref                  string   `json:"ref"`
	Kind                 string   `json:"kind"` // block | anchor
	AnchorID             string   `json:"anchor_id,omitempty"`
	QRefID               string   `json:"qref_id,omitempty"`
	BookID               string   `json:"book_id"`
	BookTitle            string   `json:"book_title,omitempty"`
	BookAuthor           string   `json:"book_author,omitempty"`
	WorkID               string   `json:"work_id,omitempty"`
	RevisionID           string   `json:"revision_id,omitempty"`
	BlockID              string   `json:"block_id,omitempty"`
	SectionID            string   `json:"section_id,omitempty"`
	SectionPath          []string `json:"section_path,omitempty"`
	Zone                 string   `json:"zone,omitempty"`
	Contributor          string   `json:"contributor,omitempty"`
	ContributorRole      string   `json:"contributor_role,omitempty"`
	PageLabel            string   `json:"page_label,omitempty"`
	BlockKind            string   `json:"block_kind,omitempty"`
	Quote                string   `json:"quote,omitempty"`
	Context              []string `json:"context,omitempty"`
	AnchorIDs            []string `json:"anchor_ids,omitempty"`
	AnchorExact          []string `json:"anchor_exact,omitempty"`
	AttributionDrift     bool     `json:"attribution_drift,omitempty"`
	AttributionDriftNote string   `json:"attribution_drift_note,omitempty"`
	Stance               string   `json:"stance,omitempty"`
	Proposer             string   `json:"proposer,omitempty"`
	Proposition          string   `json:"proposition,omitempty"`
	Qualifiers           []string `json:"qualifiers,omitempty"`
}

// VerificationResult reports trigger decisions, structured claim checks, bounded re-read
// usage, and the optionally downgraded answer.
type VerificationResult struct {
	Triggered        bool         `json:"triggered"`
	TriggerReasons   []string     `json:"trigger_reasons,omitempty"`
	Claims           []ClaimCheck `json:"claims,omitempty"`
	Verdicts         []ClaimCheck `json:"verdicts,omitempty"`
	RereadCount      int          `json:"reread_count"`
	RereadTool       string       `json:"reread_tool,omitempty"`
	RereadSummary    string       `json:"reread_summary,omitempty"`
	RereadOutputSize int          `json:"reread_output_size,omitempty"`
	ModelCalled      bool         `json:"model_called"`
	ModelError       string       `json:"model_error,omitempty"`
	CostUSD          float64      `json:"cost_usd,omitempty"`
	Downgraded       bool         `json:"downgraded"`
	Quarantined      bool         `json:"quarantined"`
	Notice           string       `json:"notice,omitempty"`
	Answer           string       `json:"answer"`
}

// VerificationBudget bounds the optional single post-answer re-read.
type VerificationBudget struct {
	RemainingToolCalls     int
	RemainingEvidenceRunes int
	MaxWindow              int
}

// PostAnswerVerifier checks risky/complex answers against visible evidence only.
type PostAnswerVerifier struct {
	Lib         *library.Library
	Meta        storage.MetaStore
	Provider    llm.ModelProvider
	Model       string
	Temperature float64
	MaxRereads  int
	MaxClaims   int
}

// NewPostAnswerVerifier constructs a verifier bound to read-only storage services.
func NewPostAnswerVerifier(lib *library.Library, meta storage.MetaStore, prov llm.ModelProvider) *PostAnswerVerifier {
	return &PostAnswerVerifier{
		Lib:        lib,
		Meta:       meta,
		Provider:   prov,
		MaxRereads: 1,
		MaxClaims:  64,
	}
}

func (v *PostAnswerVerifier) maxRereads() int {
	if v.MaxRereads <= 0 {
		return 1
	}
	if v.MaxRereads > 1 {
		return 1 // bounded: at most one re-read per answer
	}
	return 1
}

func (v *PostAnswerVerifier) maxClaims() int {
	if v.MaxClaims <= 0 {
		return 64
	}
	return v.MaxClaims
}

var (
	reContrastTrigger   = regexp.MustCompile(`(?i)反驳|反对|质疑|相反|反例|然而|但是|对立|冲突|不同于|而非|相反于|对比|比较|区别|差异|counter[ -]?(?:argument|example)?|refut|contrast|however|whereas|unlike|disagree|contradict|not true|rather than|instead|on the contrary|versus|\bvs\b`)
	reCompareQuestion   = regexp.MustCompile(`(?i)比较|对比|异同|区别|差异|相比|相对于|与之相比|compare|contrast|difference|versus|\bvs\b|between`)
	reCompareAnswer     = regexp.MustCompile(`(?i)相比之下|相比于|相比|两者|分别|差异|不同|相似|一致|whereas|while .* while|unlike|in contrast|compared with|on the other hand`)
	reConditionMarker   = regexp.MustCompile(`(?i)只有在?|仅在|仅当|唯有|只有.*(?:才|方|可)|除非|如果|若是|倘若|前提|条件(?:下|是)|情况下|在.{0,24}条件|在.{0,24}情况|才(?:能|可|会|成立)|方可|subject to|provided that|only if|unless|on the condition|in the case where|only when|\bif\b`)
	reConditionClaim    = regexp.MustCompile(`(?i)只有在?|仅在|仅当|唯有|只有|除非|如果|若是|倘若|前提|条件下|情况下|才(?:能|可|会|成立)|subject to|provided that|only if|unless|on the condition|only when|\bif\b|\bwhen\b`)
	reInferenceMarker   = regexp.MustCompile(`(?i)因此|所以|综上|由此可见|可见|由此|从而|粵|因而|hence|therefore|thus|consequently|in conclusion|as a result|it follows`)
	reClaimCitation     = regexp.MustCompile(`\[\^([A-Za-z0-9_\-]+)\]|\{\{quote:([A-Za-z0-9_\-]+)\}\}`)
	reFootnoteDefLine   = regexp.MustCompile(`^\[\^[^\]]+\]:`)
	reVerifierMarker    = regexp.MustCompile(`【(?:核验降级|证据不足|待核实|已降级)[^】]*】`)
	reCitationInjection = regexp.MustCompile(`\[\^[^\]]*\]|\{\{quote:[^}]*\}\}`)
	reUniversalMarker   = regexp.MustCompile(`(?i)所有|全部|必然|一定|总是|从不|永远|无一|任何|always|all\b|never|must\b|every|certainly|definitely`)
	reHedgeMarker       = regexp.MustCompile(`(?i)可能|也许|或许|有时|往往|通常|一般|多半|大概|若干|某些|部分|据说|may\b|might\b|could\b|perhaps|sometimes|often|usually|generally|some\b|likely|tend to`)
)

// NeedsVerification decides selectively whether this answer is a risky/complex synthesis.
func (v *PostAnswerVerifier) NeedsVerification(question, answer string, evidence []VisibleEvidence) (bool, []string) {
	if len(evidence) == 0 {
		return false, nil
	}
	claims := splitClaimSentences(answer)
	if len(claims) == 0 {
		return false, nil
	}
	evidenceHasCondition := false
	for _, ev := range evidence {
		if ev.AttributionDrift {
			evidenceHasCondition = true
		}
		if reConditionMarker.MatchString(ev.Quote) {
			evidenceHasCondition = true
		}
		for _, c := range ev.Context {
			if reConditionMarker.MatchString(c) {
				evidenceHasCondition = true
			}
		}
	}
	var reasons []string
	distinctBooks := map[string]bool{}
	distinctWorks := map[string]bool{}
	for _, ev := range evidence {
		if ev.BookID != "" {
			distinctBooks[ev.BookID] = true
		}
		wk := ev.WorkID
		if wk == "" {
			wk = ev.BookID
		}
		if wk != "" {
			distinctWorks[wk] = true
		}
	}
	refsInAnswer := extractClaimRefs(answer)
	if len(distinctBooks) >= 2 && (reCompareQuestion.MatchString(question) || reCompareAnswer.MatchString(answer) || len(distinctWorks) >= 2 && len(refsInAnswer) >= 2) {
		reasons = append(reasons, "multi_book_comparison")
	}
	if reContrastTrigger.MatchString(answer) && (len(refsInAnswer) > 0 || len(evidence) >= 2 || reCompareQuestion.MatchString(question)) {
		reasons = append(reasons, "refutation_or_contrast")
	}
	if reConditionClaim.MatchString(answer) || evidenceHasCondition {
		reasons = append(reasons, "conditional_qualifier")
	}
	if len(claims) >= 3 && len(evidence) >= 2 && (len(refsInAnswer) >= 2 || reInferenceMarker.MatchString(answer)) {
		reasons = append(reasons, "multi_step_synthesis")
	} else if reInferenceMarker.MatchString(answer) && len(claims) >= 2 && len(evidence) >= 2 && len(refsInAnswer) >= 2 {
		reasons = append(reasons, "multi_step_synthesis")
	}
	// Avoid double counting works when comparison already added.
	if len(reasons) == 0 {
		return false, nil
	}
	return true, dedupeStrings(reasons)
}

// Verify runs verification using ledger visible evidence and budget defaults.
func (v *PostAnswerVerifier) Verify(ctx context.Context, question, answer string, ledger *turnLedger) (*VerificationResult, error) {
	return v.VerifyWithBudget(ctx, question, answer, ledger, VerificationBudget{RemainingToolCalls: 1, RemainingEvidenceRunes: 24000})
}

// VerifyWithBudget runs selective risk-triggered post-answer verification.
func (v *PostAnswerVerifier) VerifyWithBudget(ctx context.Context, question, answer string, ledger *turnLedger, budget VerificationBudget) (*VerificationResult, error) {
	if v == nil || ledger == nil {
		return &VerificationResult{Answer: answer}, nil
	}
	evidence := ledger.snapshotVisibleEvidence()
	triggered, reasons := v.NeedsVerification(question, answer, evidence)
	if !triggered {
		return &VerificationResult{Triggered: false, Answer: answer}, nil
	}
	res, err := v.verifyWithEvidence(ctx, question, answer, evidence, func(target VisibleEvidence) (string, string, bool) {
		if budget.RemainingToolCalls <= 0 || budget.RemainingEvidenceRunes <= 0 {
			return "", "", false
		}
		window := 1
		if budget.MaxWindow > 0 && budget.MaxWindow < window {
			window = budget.MaxWindow
		}
		if target.Kind == "anchor" && target.AnchorID != "" {
			out, sum, err := ledger.toolGetWindow(ctx, "", target.AnchorID, window)
			if err != nil || strings.TrimSpace(out) == "" || strings.HasPrefix(out, "未找到") {
				return "", "", false
			}
			return out, sum, true
		}
		if target.BlockID != "" {
			out, sum, err := ledger.toolGetWindow(ctx, target.BlockID, "", window)
			if err != nil || strings.TrimSpace(out) == "" || strings.HasPrefix(out, "未找到") {
				return "", "", false
			}
			return out, sum, true
		}
		return "", "", false
	}, ledger)
	if err != nil {
		return nil, err
	}
	res.TriggerReasons = reasons
	return res, nil
}

// VerifyAnswer verifies an answer against an explicit snapshot of visible evidence.
// It never reads hidden library content and never mints citations.
func (v *PostAnswerVerifier) VerifyAnswer(ctx context.Context, question, answer string, evidence []VisibleEvidence) (*VerificationResult, error) {
	if v == nil {
		return &VerificationResult{Answer: answer}, nil
	}
	triggered, reasons := v.NeedsVerification(question, answer, evidence)
	if !triggered {
		return &VerificationResult{Triggered: false, Answer: answer}, nil
	}
	res, err := v.verifyWithEvidence(ctx, question, answer, evidence, nil, nil)
	if err != nil {
		return nil, err
	}
	res.TriggerReasons = reasons
	return res, nil
}

type rereadFunc func(VisibleEvidence) (output string, summary string, ok bool)

func (v *PostAnswerVerifier) verifyWithEvidence(ctx context.Context, question, answer string, evidence []VisibleEvidence, reread rereadFunc, ledger *turnLedger) (*VerificationResult, error) {
	result := &VerificationResult{Triggered: true, Answer: answer}
	spans := splitClaimSentences(answer)
	if len(spans) > v.maxClaims() {
		spans = spans[:v.maxClaims()]
	}
	if len(spans) == 0 {
		return result, nil
	}
	evidenceByRef := buildEvidenceLookup(evidence)

	// 1. Ask the model to verify every claim against ONLY visible evidence.
	modelClaims, modelReread, modelText, resp, callErr := v.callModelVerifier(ctx, question, answer, spans, evidence)
	if resp != nil {
		result.CostUSD += resp.CostUSD
	}
	if callErr != nil {
		if errors.Is(callErr, context.Canceled) || errors.Is(callErr, context.DeadlineExceeded) {
			return nil, callErr
		}
		result.ModelError = sanitizeVerifierText(callErr.Error(), 200)
	} else {
		result.ModelCalled = true
	}
	if len(modelClaims) == 0 && strings.TrimSpace(modelText) != "" {
		// Model returned prose instead of JSON: fall back to deterministic checks only.
		result.ModelError = "verifier response was not structured JSON"
	}

	claims := make([]ClaimCheck, len(spans))
	for i, sp := range spans {
		det := deterministicClaimCheck(sp.text, evidence, evidenceByRef)
		mc, ok := matchModelClaim(i, sp.text, spans, modelClaims)
		if ok {
			claims[i] = mergeModelVerdict(i, sp.text, mc, det, evidence, evidenceByRef)
		} else {
			claims[i] = det
			if det.Verdict != VerdictSupported && det.Note == "" {
				claims[i].Note = "verifier 未对该句给出结构化结论，按可见证据保守判定"
			}
		}
		claims[i].Index = i
		claims[i].Claim = sp.text
		claims[i].EvidenceScope = sanitizeEvidenceScope(claims[i].EvidenceScope, evidenceByRef)
		if claims[i].Verdict == "" {
			claims[i].Verdict = VerdictInsufficient
		}
		if claims[i].Note != "" {
			claims[i].Note = sanitizeVerifierText(claims[i].Note, 240)
		}
	}

	// 2. At most ONE bounded re-read when an unsupported claim has a visible target.
	needReread := false
	if modelReread != "" {
		needReread = true
	}
	if !needReread {
		for _, c := range claims {
			if c.Verdict != VerdictSupported {
				needReread = true
				break
			}
		}
	}
	if needReread && reread != nil && v.maxRereads() > 0 {
		target, ok := selectRereadTarget(spans, claims, evidence, evidenceByRef, modelReread)
		if ok {
			if out, sum, did := reread(target); did {
				result.RereadCount = 1
				result.RereadTool = "get_attribution_window"
				result.RereadSummary = sum
				result.RereadOutputSize = utf8.RuneCountInString(out)
				if ledger != nil {
					evidence = ledger.snapshotVisibleEvidence()
					evidenceByRef = buildEvidenceLookup(evidence)
				}
				// Re-evaluate unsupported claims with the refreshed visible evidence.
				for i, sp := range spans {
					if claims[i].Verdict == VerdictSupported {
						continue
					}
					det2 := deterministicClaimCheck(sp.text, evidence, evidenceByRef)
					if det2.Verdict == VerdictSupported {
						claims[i].Verdict = VerdictSupported
						claims[i].EvidenceScope = det2.EvidenceScope
						claims[i].Note = "单次限定重读后，该论断可由可见原典证据支持"
						claims[i].rule = det2.rule
					} else if det2.Verdict == VerdictContradicted && claims[i].Verdict == VerdictInsufficient {
						claims[i].Verdict = VerdictContradicted
						claims[i].EvidenceScope = det2.EvidenceScope
						claims[i].Note = det2.Note
						claims[i].rule = det2.rule
					}
				}
			}
		}
	}

	// 3. Apply downgrade / quarantine markers and an honest notice.
	downgraded := false
	var badChecks []ClaimCheck
	for i := range claims {
		if claims[i].Verdict != VerdictSupported {
			downgraded = true
			badChecks = append(badChecks, claims[i])
		}
	}
	result.Claims = claims
	result.Verdicts = append([]ClaimCheck(nil), claims...)
	if !downgraded {
		result.Answer = answer
		return result, nil
	}
	result.Downgraded = true
	result.Quarantined = true
	modified := annotateDowngradedClaims(answer, spans, claims)
	notice := buildVerificationNotice(badChecks)
	if notice != "" {
		if strings.TrimSpace(modified) != "" {
			modified = strings.TrimRight(modified, "\n") + "\n\n" + notice
		} else {
			modified = notice
		}
	}
	result.Notice = notice
	result.Answer = modified
	return result, nil
}

func (v *PostAnswerVerifier) callModelVerifier(ctx context.Context, question, answer string, spans []claimSpan, evidence []VisibleEvidence) ([]modelVerifierClaim, string, string, *llm.ChatResponse, error) {
	if v == nil || v.Provider == nil {
		return nil, "", "", nil, errors.New("verifier model provider unavailable")
	}
	var evBuf strings.Builder
	for i, ev := range evidence {
		if i >= 40 {
			fmt.Fprintf(&evBuf, "\n(%d more visible evidence items omitted)\n", len(evidence)-i)
			break
		}
		fmt.Fprintf(&evBuf, "\n[%d] ref=%s kind=%s book=%s(%s)", i+1, ev.Ref, ev.Kind, ev.BookTitle, ev.BookID)
		if ev.SectionID != "" || len(ev.SectionPath) > 0 {
			fmt.Fprintf(&evBuf, " section=%s path=%s", ev.SectionID, strings.Join(ev.SectionPath, " / "))
		}
		if ev.Zone != "" || ev.Contributor != "" || ev.ContributorRole != "" {
			fmt.Fprintf(&evBuf, " zone=%s contributor=%s role=%s", ev.Zone, ev.Contributor, ev.ContributorRole)
		}
		if ev.Stance != "" || ev.Proposer != "" {
			fmt.Fprintf(&evBuf, " stance=%s proposer=%s", ev.Stance, ev.Proposer)
		}
		if ev.AttributionDrift {
			fmt.Fprintf(&evBuf, " attribution_drift=true note=%s", ev.AttributionDriftNote)
		}
		if ev.Quote != "" {
			fmt.Fprintf(&evBuf, "\n    quote: %s", ev.Quote)
		}
		for _, ctxLine := range ev.Context {
			fmt.Fprintf(&evBuf, "\n    context: %s", ctxLine)
		}
		if len(ev.AnchorIDs) > 0 {
			fmt.Fprintf(&evBuf, "\n    anchors: %s", strings.Join(ev.AnchorIDs, ", "))
		}
		evBuf.WriteByte('\n')
	}
	var claimBuf strings.Builder
	for i, sp := range spans {
		fmt.Fprintf(&claimBuf, "%d. %s\n", i, sp.text)
	}
	system := `You are a strict post-answer grounding verifier. Check every claim sentence in the ANSWER against ONLY the VISIBLE EVIDENCE list rendered in this turn. Never use outside knowledge, never infer unseen content, and never invent counterarguments, quotations, or evidence.
For each claim return exactly one verdict:
- "supported": every substantive part is directly supported by visible evidence, including speaker/voice (author vs translator/editor/quoted speaker), stance/polarity, conditions/qualifiers, and scope.
- "contradicted": visible evidence directly conflicts in stance, polarity, attribution, or conditions.
- "insufficient": visible evidence does not establish the claim, omits required evidence, or the claim drops a condition/qualifier. Absence of evidence must not be treated as evidence of absence.
Check voice/attribution, author stance, conditions/qualifiers, and scope explicitly. Return JSON only:
{"claims":[{"index":0,"claim":"...","verdict":"supported|contradicted|insufficient","evidence_scope":["<exact ref from VISIBLE EVIDENCE>"],"note":"short reason"}],"reread":{"anchor_id":"optional a_ id or block_id when one bounded attribution-window reread is needed"}}
If no bounded reread is needed, omit "reread".`
	user := fmt.Sprintf("QUESTION:\n%s\n\nANSWER CLAIMS TO VERIFY:\n%s\n\nVISIBLE EVIDENCE (ONLY ALLOWED GROUNDS):%s", question, claimBuf.String(), evBuf.String())
	req := llm.ChatRequest{
		Model: v.Model,
		Messages: []llm.Message{
			{Role: "system", Content: system},
			{Role: "user", Content: user},
		},
		Temperature: 0,
		MaxTokens:   1800,
		BypassCache: true,
	}
	resp, err := v.Provider.ChatText(ctx, req)
	if err != nil {
		return nil, "", "", resp, err
	}
	if resp == nil {
		return nil, "", "", nil, errors.New("verifier returned empty response")
	}
	claims, reread := parseVerifierModelOutput(resp.Content)
	return claims, reread, resp.Content, resp, nil
}

type modelVerifierClaim struct {
	index    int
	hasIndex bool
	claim    string
	verdict  ClaimVerdict
	scope    []string
	note     string
}

func parseVerifierModelOutput(content string) ([]modelVerifierClaim, string) {
	raw := extractJSONValue(strings.TrimSpace(content))
	if raw == "" {
		return nil, ""
	}
	var root any
	if err := json.Unmarshal([]byte(raw), &root); err != nil {
		return nil, ""
	}
	var list []any
	reread := ""
	switch x := root.(type) {
	case []any:
		list = x
	case map[string]any:
		for _, key := range []string{"claims", "verdicts", "results", "checks"} {
			if arr, ok := x[key].([]any); ok {
				list = arr
				break
			}
		}
		reread = parseRereadHint(x)
	}
	var out []modelVerifierClaim
	for _, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		mc := modelVerifierClaim{}
		for _, k := range []string{"index", "claim_index", "idx"} {
			if v, ok := m[k].(float64); ok {
				mc.index = int(v)
				mc.hasIndex = true
				break
			}
		}
		for _, k := range []string{"claim", "sentence", "text", "statement"} {
			if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
				mc.claim = strings.TrimSpace(v)
				break
			}
		}
		for _, k := range []string{"verdict", "status", "result", "label"} {
			if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
				mc.verdict = normalizeVerdict(v)
				break
			}
		}
		if mc.verdict == "" {
			continue
		}
		for _, k := range []string{"evidence_scope", "evidenceScope", "EvidenceScope", "scope", "evidence", "refs"} {
			if v, exists := m[k]; exists {
				mc.scope = extractScopeRefs(v)
				if len(mc.scope) > 0 {
					break
				}
			}
		}
		for _, k := range []string{"note", "reason", "explanation", "Note"} {
			if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
				mc.note = strings.TrimSpace(v)
				break
			}
		}
		out = append(out, mc)
	}
	return out, reread
}

func parseRereadHint(root map[string]any) string {
	for _, key := range []string{"reread", "re_read", "reread_request", "needs_reread_request"} {
		v, ok := root[key]
		if !ok {
			continue
		}
		switch x := v.(type) {
		case string:
			if strings.TrimSpace(x) != "" {
				return strings.TrimSpace(x)
			}
		case bool:
			if x {
				return "requested"
			}
		case map[string]any:
			for _, k := range []string{"anchor_id", "block_id", "ref", "target"} {
				if s, ok := x[k].(string); ok && strings.TrimSpace(s) != "" {
					return strings.TrimSpace(s)
				}
			}
			return "requested"
		}
	}
	if b, ok := root["needs_reread"].(bool); ok && b {
		return "requested"
	}
	return ""
}

func extractJSONValue(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "```") {
		if nl := strings.IndexByte(s, '\n'); nl >= 0 {
			s = s[nl+1:]
		}
		if end := strings.LastIndex(s, "```"); end >= 0 {
			s = s[:end]
		}
		s = strings.TrimSpace(s)
	}
	for i := 0; i < len(s); i++ {
		if s[i] != '{' && s[i] != '[' {
			continue
		}
		open, close := byte('}'), byte(']')
		if s[i] == '[' {
			open, close = '[', ']'
		}
		depth := 0
		inStr, esc := false, false
		for j := i; j < len(s); j++ {
			c := s[j]
			if inStr {
				if esc {
					esc = false
				} else if c == '\\' {
					esc = true
				} else if c == '"' {
					inStr = false
				}
				continue
			}
			if c == '"' {
				inStr = true
				continue
			}
			if c == open {
				depth++
			} else if c == close {
				depth--
				if depth == 0 {
					return s[i : j+1]
				}
			}
		}
	}
	return ""
}

func normalizeVerdict(s string) ClaimVerdict {
	v := strings.ToLower(strings.TrimSpace(s))
	v = strings.Trim(v, `"'`)
	switch v {
	case "supported", "support", "supported_by_evidence", "verified", "ok", "true", "pass", "entailed":
		return VerdictSupported
	case "contradicted", "contradict", "contradicts", "conflict", "conflicting", "refuted", "refute", "false", "opposite", "inconsistent":
		return VerdictContradicted
	case "insufficient", "inconclusive", "unknown", "unsupported", "not_supported", "not supported", "missing", "uncertain", "not_found", "not found", "needs_review":
		return VerdictInsufficient
	}
	if strings.Contains(v, "contradict") || strings.Contains(v, "conflict") {
		return VerdictContradicted
	}
	if strings.Contains(v, "support") || strings.Contains(v, "verified") {
		return VerdictSupported
	}
	if strings.Contains(v, "insuffic") || strings.Contains(v, "unsupported") || strings.Contains(v, "unknown") {
		return VerdictInsufficient
	}
	return ""
}

func extractScopeRefs(v any) []string {
	var out []string
	add := func(s string) {
		s = strings.TrimSpace(s)
		s = strings.Trim(s, "`\"' [](){}^")
		if s != "" {
			out = append(out, s)
		}
	}
	switch x := v.(type) {
	case string:
		for _, part := range strings.FieldsFunc(x, func(r rune) bool { return r == ',' || r == ';' || r == '，' || r == '；' || unicode.IsSpace(r) }) {
			add(part)
		}
	case []any:
		for _, it := range x {
			switch y := it.(type) {
			case string:
				add(y)
			case map[string]any:
				for _, k := range []string{"ref", "id", "anchor_id", "qref_id", "block_id", "section_id", "book_id"} {
					if s, ok := y[k].(string); ok {
						add(s)
					}
				}
			}
		}
	case []string:
		for _, s := range x {
			add(s)
		}
	case map[string]any:
		for _, k := range []string{"refs", "ref", "anchor_ids", "anchor_id", "qref_id", "block_ids", "block_id", "section_ids", "section_id", "book_ids", "book_id"} {
			if val, ok := x[k]; ok {
				out = append(out, extractScopeRefs(val)...)
			}
		}
	}
	return dedupeStrings(out)
}

func buildEvidenceLookup(evidence []VisibleEvidence) map[string]VisibleEvidence {
	lookup := make(map[string]VisibleEvidence, len(evidence)*4)
	put := func(key string, ev VisibleEvidence) {
		key = strings.TrimSpace(strings.Trim(key, "[]^"))
		if key != "" {
			lookup[strings.ToLower(key)] = ev
		}
	}
	for _, ev := range evidence {
		put(ev.Ref, ev)
		put(ev.QRefID, ev)
		put(ev.AnchorID, ev)
		put(ev.BlockID, ev)
		if ev.Kind == "block" {
			for _, aid := range ev.AnchorIDs {
				put(aid, ev)
			}
		}
	}
	return lookup
}

func sanitizeEvidenceScope(scope EvidenceScope, lookup map[string]VisibleEvidence) EvidenceScope {
	var out EvidenceScope
	seen := map[string]bool{}
	for _, ref := range scope.Refs {
		ev, ok := lookup[strings.ToLower(strings.Trim(ref, "[]^"))]
		if !ok {
			continue
		}
		key := ev.Ref
		if key == "" {
			key = ev.AnchorID + "|" + ev.QRefID
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		out.Refs = append(out.Refs, ev.Ref)
		if ev.BookID != "" {
			out.BookIDs = appendUnique(out.BookIDs, ev.BookID)
		}
		if ev.SectionID != "" {
			out.SectionIDs = appendUnique(out.SectionIDs, ev.SectionID)
		}
		if ev.BlockID != "" {
			out.BlockIDs = appendUnique(out.BlockIDs, ev.BlockID)
		}
		if ev.AnchorID != "" {
			out.AnchorIDs = appendUnique(out.AnchorIDs, ev.AnchorID)
		}
		for _, aid := range ev.AnchorIDs {
			out.AnchorIDs = appendUnique(out.AnchorIDs, aid)
		}
	}
	sort.Strings(out.Refs)
	sort.Strings(out.BookIDs)
	sort.Strings(out.SectionIDs)
	sort.Strings(out.BlockIDs)
	sort.Strings(out.AnchorIDs)
	return out
}

func mergeModelVerdict(index int, claim string, mc modelVerifierClaim, det ClaimCheck, evidence []VisibleEvidence, lookup map[string]VisibleEvidence) ClaimCheck {
	scope := sanitizeEvidenceScope(EvidenceScope{Refs: mc.scope}, lookup)
	// If the model omitted scope, fall back to refs cited by the claim and deterministic scope.
	if len(scope.Refs) == 0 {
		var cited []string
		for _, r := range claimCitationRefs(claim) {
			cited = append(cited, r)
		}
		scope = sanitizeEvidenceScope(EvidenceScope{Refs: append(cited, det.EvidenceScope.Refs...)}, lookup)
	}
	out := ClaimCheck{Index: index, Claim: claim, Verdict: mc.verdict, EvidenceScope: scope, Note: mc.note}
	out.rule = "model"
	switch mc.verdict {
	case VerdictSupported:
		if len(scope.Refs) == 0 && det.Verdict != VerdictSupported {
			// A supported verdict without any visible evidence reference is not grounded.
			out.Verdict = VerdictInsufficient
			out.Note = "verifier 标记 supported 但未引用本轮可见证据"
			out.rule = "ungrounded_supported"
			return out
		}
		if det.Verdict == VerdictContradicted || det.rule == "dropped_qualifier" || det.rule == "voice_mismatch" || det.rule == "attribution_drift" {
			out.Verdict = det.Verdict
			if out.Verdict == "" {
				out.Verdict = VerdictInsufficient
			}
			out.EvidenceScope = mergeScopes(det.EvidenceScope, scope, lookup)
			out.Note = det.Note
			out.rule = det.rule
		} else if len(scope.Refs) == 0 {
			out.EvidenceScope = det.EvidenceScope
		}
	case VerdictContradicted:
		if len(scope.Refs) == 0 && det.Verdict != VerdictContradicted {
			out.Verdict = VerdictInsufficient
			out.Note = "verifier 标记 contradicted 但未引用本轮可见证据"
			out.EvidenceScope = det.EvidenceScope
			out.rule = "ungrounded_contradiction"
			return out
		}
		if det.Verdict == VerdictContradicted {
			out.EvidenceScope = mergeScopes(det.EvidenceScope, scope, lookup)
			if out.Note == "" {
				out.Note = det.Note
			}
		}
	case VerdictInsufficient:
		if len(out.EvidenceScope.Refs) == 0 {
			out.EvidenceScope = det.EvidenceScope
		}
		if out.Note == "" {
			out.Note = det.Note
		}
		if out.Note == "" {
			out.Note = "本轮可见原典证据不足以确认该论断"
		}
	}
	if out.Verdict == "" {
		out.Verdict = VerdictInsufficient
	}
	out.Note = sanitizeVerifierText(out.Note, 240)
	return out
}

func mergeScopes(a, b EvidenceScope, lookup map[string]VisibleEvidence) EvidenceScope {
	refs := append(append([]string(nil), a.Refs...), b.Refs...)
	return sanitizeEvidenceScope(EvidenceScope{Refs: refs}, lookup)
}

func matchModelClaim(idx int, sentence string, spans []claimSpan, modelClaims []modelVerifierClaim) (modelVerifierClaim, bool) {
	normSentence := normalizeClaimCompare(sentence)
	// 1. index match
	for _, mc := range modelClaims {
		if mc.hasIndex && mc.index == idx {
			if mc.claim == "" || normalizeClaimCompare(mc.claim) == normSentence || strings.Contains(normalizeClaimCompare(mc.claim), normSentence) || strings.Contains(normSentence, normalizeClaimCompare(mc.claim)) {
				return mc, true
			}
		}
	}
	// 2. text match
	for _, mc := range modelClaims {
		if mc.claim == "" {
			continue
		}
		nm := normalizeClaimCompare(mc.claim)
		if nm == normSentence || (len(nm) >= 6 && (strings.Contains(normSentence, nm) || strings.Contains(nm, normSentence))) {
			return mc, true
		}
	}
	// 3. positional match when counts align
	if len(modelClaims) == len(spans) {
		mc := modelClaims[idx]
		if !mc.hasIndex || mc.index == idx {
			return mc, true
		}
	}
	return modelVerifierClaim{}, false
}

func normalizeClaimCompare(s string) string {
	s = reCitationInjection.ReplaceAllString(s, "")
	s = strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || unicode.IsPunct(r) {
			return -1
		}
		return unicode.ToLower(r)
	}, s)
	return s
}

// deterministicClaimCheck is a conservative evidence-only fallback / safety rail.
func deterministicClaimCheck(claim string, evidence []VisibleEvidence, lookup map[string]VisibleEvidence) ClaimCheck {
	out := ClaimCheck{Verdict: VerdictInsufficient}
	citedRefs := claimCitationRefs(claim)
	var items []VisibleEvidence
	seenItem := map[string]bool{}
	addItem := func(ev VisibleEvidence) {
		key := ev.Ref + "|" + ev.AnchorID + "|" + ev.QRefID
		if !seenItem[key] {
			seenItem[key] = true
			items = append(items, ev)
		}
	}
	missingCited := false
	var missingRefs []string
	for _, ref := range citedRefs {
		if ev, ok := lookup[strings.ToLower(strings.Trim(ref, "[]^"))]; ok {
			addItem(ev)
		} else {
			missingCited = true
			missingRefs = append(missingRefs, ref)
		}
	}
	if len(items) == 0 {
		// No explicit citation: find best matching visible evidence by term overlap.
		claimTerms := extractClaimTerms(claim)
		bestScore := 0.0
		var best []VisibleEvidence
		for _, ev := range evidence {
			evText := evidenceText(ev)
			shared, coverage := termOverlap(claimTerms, extractClaimTerms(evText))
			score := coverage + float64(shared)*0.05
			if shared == 0 {
				continue
			}
			if score > bestScore+1e-9 {
				bestScore = score
				best = []VisibleEvidence{ev}
			} else if score > bestScore-1e-9 {
				best = append(best, ev)
			}
		}
		for _, ev := range best {
			addItem(ev)
		}
	}
	if missingCited && len(items) == 0 {
		out.Note = "引用的证据不在本轮可见范围内"
		out.rule = "invalid_citation"
		return out
	}
	if len(items) == 0 {
		out.Note = "本轮可见原典证据未提供与该论断对应的依据"
		out.rule = "no_visible_evidence"
		return out
	}

	claimClauses := splitAssertionClauses(claim)
	claimTextAll := stripClaimMarkup(claim)
	claimTermsAll := extractClaimTerms(claimTextAll)
	claimHasCondition := reConditionClaim.MatchString(claimTextAll)
	claimHasHedge := reHedgeMarker.MatchString(claimTextAll)
	claimHasUniversal := reUniversalMarker.MatchString(claimTextAll)
	claimRefute := hasRefuteStance(claimTextAll)

	var checkedScopes EvidenceScope
	supportCount := 0
	contradicted := false
	contradictionRule := ""
	contradictionNote := ""
	insufficientRule := ""
	insufficientNote := ""

	for _, ev := range items {
		if ev.AttributionDrift {
			contradicted = true
			contradictionRule = "attribution_drift"
			contradictionNote = "所引证据存在归属漂移，需人工复核后再采信"
			checkedScopes.Refs = append(checkedScopes.Refs, ev.Ref)
			break
		}
		evText := evidenceText(ev)
		// Attribution/voice check: asserting author voice from non-author contributor/zone.
		role := strings.ToLower(strings.TrimSpace(ev.ContributorRole))
		zone := strings.ToLower(strings.TrimSpace(ev.Zone))
		nonAuthorRole := role != "" && role != "author" && role != "original_author"
		nonBodyZone := zone != "" && zone != "body" && zone != "main" && zone != "unknown"
		if (nonAuthorRole || nonBodyZone) && regexp.MustCompile(`(?i)作者(?:认为|主张|指出|说|明确)?|author\b`).MatchString(claimTextAll) {
			// A claim attributing content to the author based on a translator/editor/paratext section.
			contradicted = true
			contradictionRule = "voice_mismatch"
			if ev.ContributorRole != "" {
				contradictionNote = fmt.Sprintf("可见证据归属为 %s(%s)，不能作为作者本人主张", ev.Contributor, ev.ContributorRole)
			} else {
				contradictionNote = fmt.Sprintf("可见证据位于 %s 区域，不能直接归属作者本人", ev.Zone)
			}
			checkedScopes.Refs = append(checkedScopes.Refs, ev.Ref)
			break
		}
		// Stance metadata from claims: avoid endorsing a refuted/opposed stance as author support.
		if ev.Stance != "" {
			st := strings.ToLower(ev.Stance)
			if (st == "refute" || st == "oppose" || st == "reject" || st == "ironic" || st == "contrary") && !claimRefute && !hasNegation(claimTextAll) {
				// Only treat as contradiction if subject terms overlap.
				shared, cov := termOverlap(claimTermsAll, extractClaimTerms(evText+" "+ev.Proposition))
				if shared >= 2 || cov >= 0.5 {
					contradicted = true
					contradictionRule = "stance_inversion"
					contradictionNote = "可见证据显示的立场为反驳/反对，与回答中的正面主张相反"
					checkedScopes.Refs = append(checkedScopes.Refs, ev.Ref)
					break
				}
			}
			if (st == "endorse" || st == "support" || st == "assert") && claimRefute {
				shared, cov := termOverlap(claimTermsAll, extractClaimTerms(evText+" "+ev.Proposition))
				if shared >= 2 || cov >= 0.5 {
					contradicted = true
					contradictionRule = "stance_inversion"
					contradictionNote = "可见证据显示的立场为支持/肯定，与回答中的反驳主张相反"
					checkedScopes.Refs = append(checkedScopes.Refs, ev.Ref)
					break
				}
			}
		}
		// Condition/qualifier dropped: evidence is conditional while claim asserts unconditionally.
		if !claimHasCondition && hasConditionInEvidence(evText) && !claimHasHedge {
			// Check that the claim actually overlaps evidence content other than condition vocabulary.
			shared, cov := termOverlap(claimTermsAll, extractClaimTerms(evText))
			if shared >= 2 || cov >= 0.5 {
				contradicted = true
				contradictionRule = "dropped_qualifier"
				contradictionNote = "可见原典带有适用条件/限定，回答删去限定条件后作了无条件断言"
				checkedScopes.Refs = append(checkedScopes.Refs, ev.Ref)
				break
			}
		}
		if !claimHasHedge && hasHedgeInEvidence(evText) && claimHasUniversal {
			shared, cov := termOverlap(claimTermsAll, extractClaimTerms(evText))
			if shared >= 2 || cov >= 0.5 {
				contradicted = true
				contradictionRule = "dropped_qualifier"
				contradictionNote = "可见原典使用有限定/或然表述，回答将其强化为绝对断言"
				checkedScopes.Refs = append(checkedScopes.Refs, ev.Ref)
				break
			}
		}

		// Clause-level polarity/stance check.
		evClauses := splitAssertionClauses(evText)
		allClausesSupported := true
		anyClauseSupported := false
		for _, cc := range claimClauses {
			ccTrim := strings.TrimSpace(cc)
			if len([]rune(ccTrim)) < 2 {
				continue
			}
			ccTerms := extractClaimTerms(ccTrim)
			if len(ccTerms) == 0 {
				continue
			}
			bestClause := ""
			bestShared := 0
			bestCov := 0.0
			for _, ec := range evClauses {
				ecTerms := extractClaimTerms(ec)
				shared, cov := termOverlap(ccTerms, ecTerms)
				if cov > bestCov || (cov == bestCov && shared > bestShared) {
					bestCov = cov
					bestShared = shared
					bestClause = ec
				}
			}
			// Also compare against full evidence text for spread-out e.g. subject and predicate in adjacent clauses.
			evShare, evCov := termOverlap(ccTerms, extractClaimTerms(evText))
			if evCov > bestCov {
				bestCov = evCov
				bestShared = evShare
				if bestClause == "" && bestCov >= 0.34 {
					bestClause = evText
				}
			}
			if bestClause == "" || bestShared == 0 || (bestCov < 0.34 && bestShared < 2) {
				allClausesSupported = false
				continue
			}
			clauseText := stripClaimMarkup(ccTrim)
			evClauseClean := stripClaimMarkup(bestClause)
			evNeg := hasNegation(evClauseClean)
			evRefute := hasRefuteStance(evClauseClean)
			evSupport := hasSupportStance(evClauseClean)
			ccNeg := hasNegation(clauseText)
			ccRefute := hasRefuteStance(clauseText)
			ccSupport := hasSupportStance(clauseText)
			if (evNeg && !ccNeg) || (ccNeg && !evNeg && !evRefute) ||
				(evRefute && !ccRefute && ccSupport) || (ccRefute && !evRefute && evSupport && !claimRefute) {
				contradicted = true
				contradictionRule = "stance_or_polarity_inversion"
				contradictionNote = "回答的立场/肯定否定方向与原典可见证据相反"
				checkedScopes.Refs = append(checkedScopes.Refs, ev.Ref)
				break
			}
			// Explicit opposite stance words in very short evidence but no support marker.
			if evRefute && !ccRefute && !ccNeg && bestShared >= 2 && bestCov >= 0.5 {
				contradicted = true
				contradictionRule = "stance_inversion"
				contradictionNote = "可见原典证据的语气/立场为反驳，与回答的肯定主张不符"
				checkedScopes.Refs = append(checkedScopes.Refs, ev.Ref)
				break
			}
			if evNeg != ccNeg && bestShared >= 2 && bestCov >= 0.5 && !(evRefute && ccRefute) {
				contradicted = true
				contradictionRule = "polarity_inversion"
				contradictionNote = "回答的肯定/否定方向与可见原典证据相反"
				checkedScopes.Refs = append(checkedScopes.Refs, ev.Ref)
				break
			}
			anyClauseSupported = true
			checkedScopes.Refs = append(checkedScopes.Refs, ev.Ref)
		}
		if contradicted {
			break
		}
		if anyClauseSupported && allClausesSupported {
			supportCount++
		} else {
			if insufficientRule == "" {
				insufficientRule = "partial_support"
				insufficientNote = "可见证据仅部分覆盖该句中的论断，其余部分缺少可见依据"
			}
		}
	}

	if contradicted {
		out.Verdict = VerdictContradicted
		out.Note = contradictionNote
		out.rule = contradictionRule
		out.EvidenceScope = sanitizeEvidenceScope(checkedScopes, lookup)
		return out
	}
	if supportCount > 0 && insufficientRule == "" {
		out.Verdict = VerdictSupported
		out.rule = "deterministic_supported"
		out.EvidenceScope = sanitizeEvidenceScope(checkedScopes, lookup)
		if missingCited {
			out.Note = "部分引用不在可见证据中"
		}
		return out
	}
	out.Verdict = VerdictInsufficient
	if insufficientRule == "" {
		insufficientRule = "no_clause_supported"
		insufficientNote = "本轮可见证据不足以逐项支持该论断"
	}
	out.rule = insufficientRule
	out.Note = insufficientNote
	out.EvidenceScope = sanitizeEvidenceScope(checkedScopes, lookup)
	return out
}

func evidenceText(ev VisibleEvidence) string {
	var b strings.Builder
	b.WriteString(ev.Quote)
	for _, c := range ev.Context {
		b.WriteString("\n")
		b.WriteString(c)
	}
	for _, q := range ev.Qualifiers {
		b.WriteString("\n")
		b.WriteString(q)
	}
	return b.String()
}

func hasConditionInEvidence(s string) bool {
	return reConditionMarker.MatchString(s)
}

func hasHedgeInEvidence(s string) bool {
	return reHedgeMarker.MatchString(s)
}

var reNegation = regexp.MustCompile(`(?i)不是|并非|并不|没有|未曾|未|无法|不能|不可|不应|不该|否认|否定|拒绝|反对|批评|反驳|质疑|错误|不成立|\bnot\b|\bno\b|\bnever\b|\bneither\b|\bnor\b|\bwithout\b|\bcannot\b|\bcan't\b|\bdoesn't\b|\bdon't\b|\bisn't\b|\baren't\b|\bwon't\b`)
var reRefuteStance = regexp.MustCompile(`(?i)反驳|反对|批评|否定|质疑|拒绝|驳斥|不成立|错误|refut|oppos|reject|criticiz|deny|dispute|contradict|contrar`)
var reSupportStance = regexp.MustCompile(`(?i)支持|赞同|主张|肯定|拥护|endorse|support|affirm|argue in favor|advocate`)

func hasNegation(s string) bool {
	return reNegation.MatchString(s)
}
func hasRefuteStance(s string) bool {
	return reRefuteStance.MatchString(s)
}
func hasSupportStance(s string) bool {
	return reSupportStance.MatchString(s)
}

var cjkStopRunes = map[rune]bool{
	'的': true, '了': true, '是': true, '在': true, '和': true, '与': true, '也': true, '都': true,
	'就': true, '而': true, '及': true, '或': true, '以': true, '为': true, '对': true, '于': true,
	'其': true, '之': true, '者': true, '有': true, '被': true, '把': true, '中': true, '上': true,
	'下': true, '着': true, '过': true, '得': true, '地': true, '很': true, '更': true, '最': true,
	'不': true, '没': true, '并': true, '则': true, '即': true, '同': true,
}

func extractClaimTerms(s string) map[string]bool {
	s = stripClaimMarkup(s)
	s = strings.ToLower(s)
	terms := map[string]bool{}
	var cjkBuf []rune
	flushCJK := func() {
		if len(cjkBuf) >= 2 {
			// Full short segment plus bigrams across stop-rune separators preserved in content runs.
			if len(cjkBuf) <= 6 {
				terms[string(cjkBuf)] = true
			}
			for i := 0; i < len(cjkBuf)-1; i++ {
				terms[string(cjkBuf[i:i+2])] = true
			}
		}
		cjkBuf = nil
	}
	var latin strings.Builder
	flushLatin := func() {
		tok := latin.String()
		latin.Reset()
		if len(tok) >= 2 {
			switch tok {
			case "the", "and", "that", "this", "with", "from", "have", "has", "was", "were", "are", "is", "of", "to", "in", "on", "for", "as", "by", "be", "it", "its", "at", "or", "an", "a":
				return
			}
			terms[tok] = true
		}
	}
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			flushLatin()
			if cjkStopRunes[r] {
				flushCJK()
			} else {
				cjkBuf = append(cjkBuf, r)
			}
			continue
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			flushCJK()
			latin.WriteRune(r)
			continue
		}
		flushCJK()
		flushLatin()
	}
	flushCJK()
	flushLatin()
	return terms
}

func termOverlap(claimTerms, evidenceTerms map[string]bool) (shared int, coverage float64) {
	if len(claimTerms) == 0 {
		return 0, 0
	}
	for t := range claimTerms {
		if evidenceTerms[t] {
			shared++
			continue
		}
		// Partial containment matching (e.g., 无偿性 vs 无偿).
		for et := range evidenceTerms {
			if len([]rune(t)) >= 2 && len([]rune(et)) >= 2 && (strings.Contains(t, et) || strings.Contains(et, t)) {
				shared++
				break
			}
		}
	}
	return shared, float64(shared) / float64(len(claimTerms))
}

func stripClaimMarkup(s string) string {
	s = reCitationInjection.ReplaceAllString(s, "")
	s = reVerifierMarker.ReplaceAllString(s, "")
	s = strings.TrimSpace(s)
	return s
}

func splitAssertionClauses(s string) []string {
	s = stripClaimMarkup(s)
	split := func(r rune) bool {
		switch r {
		case '，', ',', '；', ';', '。', '！', '!', '？', '?', '\n':
			return true
		}
		return false
	}
	var out []string
	for _, part := range strings.FieldsFunc(s, split) {
		part = strings.TrimSpace(part)
		if utf8.RuneCountInString(part) >= 2 {
			out = append(out, part)
		}
	}
	if len(out) == 0 && strings.TrimSpace(s) != "" {
		out = []string{strings.TrimSpace(s)}
	}
	return out
}

type claimSpan struct {
	start int
	end   int
	text  string
}

// splitClaimSentences finds body claim sentences while skipping footnote definitions and
// existing quarantine notices.
func splitClaimSentences(answer string) []claimSpan {
	var spans []claimSpan
	for _, line := range splitLinesWithOffsets(answer) {
		trimmed := strings.TrimSpace(line.text)
		if trimmed == "" || reFootnoteDefLine.MatchString(trimmed) {
			continue
		}
		if strings.HasPrefix(trimmed, "> **回答后核验") || strings.HasPrefix(trimmed, "> - #") || strings.HasPrefix(trimmed, ">   可见证据范围") {
			continue
		}
		if strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "---") || strings.HasPrefix(trimmed, "```") {
			continue
		}
		base := line.start
		content := line.text
		// Preserve markdown list/quote prefix in the output, but skip it when locating sentence starts.
		lead := 0
		for lead < len(content) {
			c := content[lead]
			if c == ' ' || c == '\t' || c == '>' || c == '-' || c == '*' || c == '#' {
				lead++
				continue
			}
			if c >= '0' && c <= '9' {
				j := lead
				for j < len(content) && content[j] >= '0' && content[j] <= '9' {
					j++
				}
				if j < len(content) && (content[j] == '.' || content[j] == ')') {
					lead = j + 1
					continue
				}
			}
			break
		}
		if lead > 0 {
			base += lead
			content = content[lead:]
		}
		runes := []rune(content)
		startByte := base
		segStart := 0
		flush := func(endRune int) {
			seg := strings.TrimSpace(string(runes[segStart:endRune]))
			if seg == "" {
				return
			}
			// Exclude answers that are only markers/quarantine or table separators.
			if strings.Contains(seg, "【待核实：原引用无效】") && utf8.RuneCountInString(stripClaimMarkup(seg)) < 6 {
				return
			}
			if reVerifierMarker.MatchString(seg) && !containsSubstantiveText(reVerifierMarker.ReplaceAllString(seg, "")) {
				return
			}
			if !containsSubstantiveText(seg) {
				return
			}
			if strings.HasPrefix(seg, "|") && strings.Count(seg, "|") >= 2 {
				return
			}
			bStart := startByte + len(string(runes[segStart:endRune])) - len(strings.TrimLeft(string(runes[segStart:endRune]), " \t\r\n"))
			bEnd := bStart + len(strings.TrimRight(string(runes[segStart:endRune]), " \t\r\n"))
			// Adjust bEnd based on trailing trim inside runes slice; simpler recompute from trimmed.
			orig := string(runes[segStart:endRune])
			leftTrimLen := len(orig) - len(strings.TrimLeft(orig, " \t\r\n"))
			rightTrimLen := len(orig) - len(strings.TrimRight(orig, " \t\r\n"))
			bStart = startByte + len(string(runes[:segStart])) + leftTrimLen
			bEnd = startByte + len(string(runes[:endRune])) - rightTrimLen
			if bEnd >= bStart && bEnd <= len(answer) {
				spans = append(spans, claimSpan{start: bStart, end: bEnd, text: seg})
			}
		}
		for i, r := range runes {
			boundary := false
			if r == '。' || r == '！' || r == '？' || r == '!' || r == '?' || r == '；' || r == ';' {
				boundary = true
			} else if r == '.' {
				next := i + 1
				if next >= len(runes) || unicode.IsSpace(runes[next]) || runes[next] == '\n' {
					// Skip decimal points and common abbreviations.
					prevDigit := i > 0 && unicode.IsDigit(runes[i-1])
					nextDigit := next < len(runes) && unicode.IsDigit(runes[next])
					if !prevDigit && !nextDigit {
						boundary = true
					}
				}
			}
			if boundary {
				flush(i + 1)
				segStart = i + 1
			}
		}
		if segStart < len(runes) {
			flush(len(runes))
		}
	}
	return spans
}

type lineSpan struct {
	start int
	text  string
}

func splitLinesWithOffsets(s string) []lineSpan {
	var out []lineSpan
	start := 0
	for i := 0; i <= len(s); i++ {
		if i == len(s) || s[i] == '\n' {
			line := s[start:i]
			if i > 0 && i <= len(s) && i-1 >= start && i-1 < len(s) && s[i-1] == '\r' {
				line = strings.TrimSuffix(line, "\r")
			}
			out = append(out, lineSpan{start: start, text: line})
			start = i + 1
		}
	}
	return out
}

func containsSubstantiveText(s string) bool {
	s = stripClaimMarkup(s)
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	n := 0
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			n++
		}
	}
	return n >= 2
}

func claimCitationRefs(s string) []string {
	matches := reClaimCitation.FindAllStringSubmatch(s, -1)
	var out []string
	for _, m := range matches {
		for i := 1; i < len(m); i++ {
			if strings.TrimSpace(m[i]) != "" {
				out = append(out, m[i])
				break
			}
		}
	}
	return dedupeStrings(out)
}

func extractClaimRefs(answer string) []string {
	matches := reClaimCitation.FindAllStringSubmatch(answer, -1)
	var out []string
	for _, m := range matches {
		for i := 1; i < len(m); i++ {
			if strings.TrimSpace(m[i]) != "" {
				out = append(out, m[i])
				break
			}
		}
	}
	return dedupeStrings(out)
}

func selectRereadTarget(spans []claimSpan, claims []ClaimCheck, evidence []VisibleEvidence, lookup map[string]VisibleEvidence, hint string) (VisibleEvidence, bool) {
	// Explicit model hint first.
	if hint != "" && hint != "requested" {
		if ev, ok := lookup[strings.ToLower(strings.Trim(hint, "[]^"))]; ok && !hasEvidenceContext(ev) {
			return ev, true
		}
	}
	// Prefer evidence items for unsupported claims that lack surrounding context.
	for i, c := range claims {
		if c.Verdict == VerdictSupported {
			continue
		}
		if i < len(spans) {
			for _, ref := range claimCitationRefs(spans[i].text) {
				if ev, ok := lookup[strings.ToLower(strings.Trim(ref, "[]^"))]; ok && !hasEvidenceContext(ev) {
					return ev, true
				}
			}
		}
		for _, ref := range c.EvidenceScope.Refs {
			if ev, ok := lookup[strings.ToLower(strings.Trim(ref, "[]^"))]; ok && !hasEvidenceContext(ev) {
				return ev, true
			}
		}
	}
	// No-context visible items can also be enriched once.
	for _, ev := range evidence {
		if !hasEvidenceContext(ev) && (ev.Kind == "anchor" || ev.BlockID != "") {
			return ev, true
		}
	}
	return VisibleEvidence{}, false
}

func hasEvidenceContext(ev VisibleEvidence) bool {
	return len(ev.Context) > 0
}

func annotateDowngradedClaims(answer string, spans []claimSpan, claims []ClaimCheck) string {
	type edit struct {
		pos  int
		text string
	}
	var edits []edit
	for i, sp := range spans {
		if i >= len(claims) || claims[i].Verdict == VerdictSupported {
			continue
		}
		marker := ""
		switch claims[i].Verdict {
		case VerdictContradicted:
			marker = "【核验降级：与本次可见原典证据不符，暂不采信】"
		default:
			marker = "【证据不足，待核实：本轮已见原典不足以支持此表述】"
		}
		if strings.Contains(answer[sp.start:sp.end], marker) {
			continue
		}
		pos := sp.end
		// Insert before trailing sentence punctuation so citation/footnote syntax stays intact.
		for pos > sp.start {
			last, size := utf8.DecodeLastRuneInString(answer[sp.start:pos])
			if last == '。' || last == '！' || last == '？' || last == '.' || last == '!' || last == '?' || last == '；' || last == ';' {
				pos -= size
			} else {
				break
			}
		}
		edits = append(edits, edit{pos: pos, text: " " + marker})
	}
	if len(edits) == 0 {
		return answer
	}
	sort.Slice(edits, func(i, j int) bool { return edits[i].pos > edits[j].pos })
	out := answer
	for _, e := range edits {
		if e.pos < 0 || e.pos > len(out) {
			continue
		}
		out = out[:e.pos] + e.text + out[e.pos:]
	}
	return out
}

func buildVerificationNotice(checks []ClaimCheck) string {
	if len(checks) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("> **回答后核验（post-answer verifier）**：以下论断未通过本轮可见原典证据核验，已降级/隔离，不代表已核实结论；未新增任何未经原典确认的反例或事实。\n")
	for _, c := range checks {
		note := sanitizeVerifierText(c.Note, 200)
		if note == "" {
			if c.Verdict == VerdictContradicted {
				note = "与可见原典证据冲突或立场/条件不符"
			} else {
				note = "本轮可见原典证据不足"
			}
		}
		fmt.Fprintf(&b, "> - #%d %s：%s", c.Index+1, c.Verdict, note)
		if len(c.EvidenceScope.Refs) > 0 {
			displayRefs := make([]string, 0, len(c.EvidenceScope.Refs))
			for _, ref := range c.EvidenceScope.Refs {
				displayRefs = append(displayRefs, strings.Trim(strings.TrimSpace(ref), "[]^"))
			}
			fmt.Fprintf(&b, "（可见证据范围：%s）", strings.Join(displayRefs, ", "))
		}
		b.WriteByte('\n')
	}
	return strings.TrimRight(b.String(), "\n")
}

func sanitizeVerifierText(s string, maxRunes int) string {
	s = reCitationInjection.ReplaceAllString(s, "")
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.Join(strings.Fields(s), " ")
	if maxRunes > 0 {
		if rs := []rune(s); len(rs) > maxRunes {
			s = string(rs[:maxRunes]) + "…"
		}
	}
	return strings.TrimSpace(s)
}

func appendUnique(slice []string, s string) []string {
	if s == "" || slices.Contains(slice, s) {
		return slice
	}
	return append(slice, s)
}

func dedupeStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}
