package pipeline

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Lan-zk/ardea/internal/anchor"
	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/llm"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/storage"
)

type LintOptions struct {
	Deep           bool `json:"deep"`
	Counterfactual bool `json:"counterfactual"`
}

var reSubpageSlug = regexp.MustCompile(`_d\d+$`)

type LintIssue struct {
	Severity string `json:"severity"`
	Kind     string `json:"kind"`
	File     string `json:"file"`
	Line     int    `json:"line"`
	Message  string `json:"message"`
	AnchorID string `json:"anchor_id,omitempty"`
}

type LintReport struct {
	Issues         []LintIssue `json:"issues"`
	CoverageGaps   []string    `json:"coverage_gaps,omitempty"`
	PagesChecked   int         `json:"pages_checked"`
	AnchorsChecked int         `json:"anchors_checked"`
	ErrorCount     int         `json:"error_count"`
	WarningCount   int         `json:"warning_count"`
}

var (
	reLintAnchor      = regexp.MustCompile(`\[\^(a_[0-9a-f]{8,32})\]`)
	reLintFootnoteDef = regexp.MustCompile(`^\[\^(a_[0-9a-f]{8,32})\]:`)
	reLintNumberedRef = regexp.MustCompile(`\[\^(\d+)\]`)
	reLintNumberedDef = regexp.MustCompile(`^\[\^(\d+)\]:`)
	reLintAnyFootnote = regexp.MustCompile(`^\[\^[^\]]+\]:`)
	reLintWikiLink    = regexp.MustCompile(`\[\[([^\]|#]+)(?:#[^\]|]+)?(?:\|[^\]]+)?\]\]`)
	reLintQuote       = regexp.MustCompile(`\{\{quote:a_[0-9a-f]{8,32}\}\}`)
)

func lintLineAnchorIDs(line string, anchors map[string]string) []string {
	var ids []string
	for _, m := range reLintAnchor.FindAllStringSubmatch(line, -1) {
		ids = append(ids, m[1])
	}
	if len(anchors) > 0 {
		for _, m := range reLintNumberedRef.FindAllStringSubmatch(line, -1) {
			if id := anchors[m[1]]; id != "" {
				ids = append(ids, id)
			}
		}
	}
	return ids
}

var lintContrastMarkers = []string{"虽然", "然而", "但是", "谬", "反驳", "however", "although", "refute"}

const deepLintFormat = `JSON: {"stance_inversion":false,"message":"...","coverage_gaps":["..."]}`

type lintCitation struct {
	anchorID string
	anchor   *model.Anchor
	file     string
	line     int
	text     string
}

type deepAuditResponse struct {
	StanceInversion bool   `json:"stance_inversion"`
	Message         string `json:"message"`
	Explanation     string `json:"explanation"`
	Issues          []struct {
		Kind        string `json:"kind"`
		Severity    string `json:"severity"`
		Message     string `json:"message"`
		Explanation string `json:"explanation"`
		AnchorID    string `json:"anchor_id"`
		File        string `json:"file"`
		Line        int    `json:"line"`
	} `json:"issues"`
	CoverageGaps []string `json:"coverage_gaps"`
}

// Lint runs deterministic wiki health checks and, when requested, deep LLM
// stance audits on cited anchors whose attribution window has contrastive cues.
func (e *Engine) Lint(ctx context.Context, opts LintOptions) (*LintReport, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	report := &LintReport{}
	pages, err := ListWikiPages(e.Lib)
	if err != nil {
		return nil, err
	}
	var concepts []model.Concept
	var groups map[string][]model.SectionCard
	if e.Meta != nil {
		concepts, err = e.Meta.ListConcepts(ctx)
		if err != nil {
			return nil, err
		}
	}
	knownSlugs := map[string]bool{}
	for _, p := range pages {
		knownSlugs[p.Slug] = true
	}
	anchorCache := map[string]*model.Anchor{}
	missingAnchors := map[string]bool{}
	checkedAnchors := map[string]bool{}
	driftReported := map[string]bool{}
	var citations []lintCitation

	lookupAnchor := func(id string) (*model.Anchor, bool, error) {
		if missingAnchors[id] {
			return nil, false, nil
		}
		if a, ok := anchorCache[id]; ok {
			return a, true, nil
		}
		if e.Meta == nil {
			missingAnchors[id] = true
			return nil, false, nil
		}
		a, err := e.Meta.GetAnchor(ctx, id)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				missingAnchors[id] = true
				return nil, false, nil
			}
			return nil, false, err
		}
		if a == nil {
			missingAnchors[id] = true
			return nil, false, nil
		}
		anchorCache[id] = a
		return a, true, nil
	}
	addIssue := func(issue LintIssue) {
		switch issue.Severity {
		case "error":
			report.ErrorCount++
		case "warning":
			report.WarningCount++
		}
		report.Issues = append(report.Issues, issue)
	}

	for _, p := range pages {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if lintSkipPage(p.RelPath) {
			continue
		}
		report.PagesChecked++
		fm := p.Frontmatter
		if e.Meta != nil && fm.SourceCardsHash != "" {
			switch fm.PageType {
			case "source", "concept", "topic", "entity", "work":
				if groups == nil {
					cards, err := e.readCards(ctx)
					if err != nil {
						return nil, err
					}
					var tree *MapTree
					var cardConcepts map[string][]string
					if t, mErr := e.LoadMap(ctx); mErr == nil && t != nil {
						tree = t
						cardConcepts = t.CardConcepts
					}
					var splits map[string]map[string]string
					if tree != nil {
						splits = tree.DomainSplits
					}
					groups = pageCardsWithMap(cards, concepts, loadDisambiguateRules(e.Lib), cardConcepts, splits)
				}
				targetCards := groups[p.Slug]
				if baseSlug, isSub := splitSubpageSlug(p.Slug); isSub {
					if len(targetCards) == 0 {
						targetCards = groups[baseSlug]
					}
					if len(fm.SourceCardHashes) > 0 && len(targetCards) > 0 {
						parentHashes, _, hErr := cardHashes(targetCards)
						if hErr == nil {
							knownParent := map[string]bool{}
							for _, h := range parentHashes {
								knownParent[h] = true
							}
							staleSub := false
							for _, sh := range fm.SourceCardHashes {
								if !knownParent[sh] {
									staleSub = true
									break
								}
							}
							if staleSub {
								addIssue(LintIssue{Severity: "warning", Kind: "stale_page", File: p.RelPath, Line: 1, Message: "来源卡片已变化，请重新编译页面"})
							}
						}
					}
				} else {
					_, hash, err := cardHashes(targetCards)
					if err != nil {
						return nil, err
					}
					if hash != fm.SourceCardsHash {
						addIssue(LintIssue{Severity: "warning", Kind: "stale_page", File: p.RelPath, Line: 1, Message: "来源卡片已变化，请重新编译页面"})
					}
				}
			}
		}
		lines := strings.Split(strings.ReplaceAll(p.RawMarkdown, "\r\n", "\n"), "\n")
		inLiteralSection := false
		for i := 0; i < len(lines); i++ {
			line := lines[i]
			lineNo := i + 1
			trimmed := strings.TrimSpace(line)

			if strings.HasPrefix(line, "## ") {
				heading := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(line, "## ")))
				inLiteralSection = strings.Contains(heading, "原文明示") ||
					strings.Contains(heading, "primary evidence") ||
					strings.Contains(heading, "direct evidence") ||
					strings.Contains(heading, "verbatim evidence") ||
					strings.Contains(heading, "textual evidence")
			}

			isFootnoteDef := false
			var defAnchorID string
			if m := reLintFootnoteDef.FindStringSubmatch(line); m != nil {
				isFootnoteDef = true
				defAnchorID = m[1]
			} else if m := reLintNumberedDef.FindStringSubmatch(line); m != nil {
				isFootnoteDef = true
				defAnchorID = fm.Anchors[m[1]]
				if defAnchorID == "" {
					addIssue(LintIssue{
						Severity: "error", Kind: "unbound_footnote",
						File: p.RelPath, Line: lineNo,
						Message: fmt.Sprintf("脚注 [^%s] 未在 frontmatter anchors 中绑定锚点", m[1]),
					})
				}
			}
			if isFootnoteDef {
				def := line
				next := i + 1
				for next < len(lines) && strings.HasPrefix(lines[next], "    ") {
					def += "\n" + lines[next]
					next++
				}
				if defAnchorID != "" {
					a, exists, lookupErr := lookupAnchor(defAnchorID)
					if lookupErr != nil {
						return nil, lookupErr
					}
					if exists {
						if quoted, ok := extractFootnoteQuote(def); ok && !quoteMatchesAnchor(quoted, a.Exact) {
							addIssue(LintIssue{
								Severity: "error", Kind: "quote_mismatch",
								File: p.RelPath, Line: lineNo,
								Message:  fmt.Sprintf("脚注 %s 引文与原锚点不一致", defAnchorID),
								AnchorID: defAnchorID,
							})
						}
					}
				}
				i = next - 1
			}

			for _, m := range reLintNumberedRef.FindAllStringSubmatch(line, -1) {
				if fm.Anchors[m[1]] == "" && !isFootnoteDef {
					addIssue(LintIssue{
						Severity: "error", Kind: "unbound_footnote",
						File: p.RelPath, Line: lineNo,
						Message: fmt.Sprintf("引用 [^%s] 未在 frontmatter anchors 中绑定锚点", m[1]),
					})
				}
			}
			for _, id := range lintLineAnchorIDs(line, fm.Anchors) {
				checkedAnchors[id] = true
				a, exists, lookupErr := lookupAnchor(id)
				if lookupErr != nil {
					return nil, lookupErr
				}
				if !exists {
					addIssue(LintIssue{
						Severity: "error", Kind: "missing_anchor",
						File: p.RelPath, Line: lineNo,
						Message:  fmt.Sprintf("锚点 %s 不存在", id),
						AnchorID: id,
					})
					continue
				}
				if a.Status == model.AnchorOrphaned {
					addIssue(LintIssue{
						Severity: "warning", Kind: "orphaned_anchor",
						File: p.RelPath, Line: lineNo,
						Message:  fmt.Sprintf("锚点 %s 已孤立（orphaned）", id),
						AnchorID: id,
					})
				} else if a.Status == model.AnchorNeedsReview {
					addIssue(LintIssue{
						Severity: "warning", Kind: "anchor_needs_review",
						File: p.RelPath, Line: lineNo,
						Message:  fmt.Sprintf("锚点 %s 需人工复核（needs_review）：%s", id, a.MigrationNote),
						AnchorID: id,
					})
				}
				if a.Status == model.AnchorActive && a.AttributionDrift && !driftReported[id] {
					driftReported[id] = true
					addIssue(LintIssue{
						Severity: "warning", Kind: "attribution_drift",
						File: p.RelPath, Line: lineNo,
						Message:  fmt.Sprintf("锚点 %s 的归属已漂移（attribution drift）：%s", id, a.AttributionDriftNote),
						AnchorID: id,
					})
				}
				if !isFootnoteDef && !lintHasFootnoteDefinition(line) {
					citations = append(citations, lintCitation{
						anchorID: id, anchor: a, file: p.RelPath, line: lineNo, text: trimmed,
					})
				}
			}

			for _, m := range reLintWikiLink.FindAllStringSubmatch(line, -1) {
				target := strings.TrimSpace(m[1])
				if target == "" {
					continue
				}
				if !knownSlugs[target] {
					addIssue(LintIssue{
						Severity: "warning", Kind: "dead_wikilink",
						File: p.RelPath, Line: lineNo,
						Message: fmt.Sprintf("双链目标 [[%s]] 不存在", target),
					})
				}
			}

			if strings.Contains(line, quarantineMarker) {
				addIssue(LintIssue{
					Severity: "warning", Kind: "quarantined_claim",
					File: p.RelPath, Line: lineNo,
					Message: "该断言原引用无效并已被隔离标注，建议重新编译或人工核实",
				})
			}
			if inLiteralSection && !lintHasFootnoteDefinition(line) && trimmed != "" {
				if !strings.HasPrefix(trimmed, "#") &&
					!reLintAnyFootnote.MatchString(trimmed) &&
					!reLintAnchor.MatchString(line) &&
					!reLintNumberedRef.MatchString(line) &&
					!reLintQuote.MatchString(line) &&
					lintIsClaimLine(trimmed) {
					addIssue(LintIssue{
						Severity: "warning", Kind: "uncited_claim",
						File: p.RelPath, Line: lineNo,
						Message: "原文明示段落包含未附锚点的内容行",
					})
				}
			}
		}
	}
	report.AnchorsChecked = len(checkedAnchors)

	for _, c := range concepts {
		if !conceptReferenced(c, pages) {
			addIssue(LintIssue{
				Severity: "warning", Kind: "orphan_concept",
				Message: fmt.Sprintf("概念 %s（%s）未被任何 Wiki 页面引用", c.ConceptID, c.Canonical),
			})
		}
	}

	if e.Meta != nil && e.Lib != nil {
		cardsDir := filepath.Dir(e.Lib.CardsPath(""))
		st, statErr := os.Stat(cardsDir)
		var entries []os.DirEntry
		var dErr error
		if statErr != nil && !os.IsNotExist(statErr) {
			addIssue(LintIssue{
				Severity: "warning", Kind: "card_read_error",
				File:    filepath.Join("build", "cards"),
				Message: fmt.Sprintf("读取节卡片目录失败：%v", statErr),
			})
		} else if statErr == nil && !st.IsDir() {
			addIssue(LintIssue{
				Severity: "warning", Kind: "card_read_error",
				File:    filepath.Join("build", "cards"),
				Message: fmt.Sprintf("读取节卡片目录失败：%s 不是目录", cardsDir),
			})
		} else if statErr == nil {
			entries, dErr = os.ReadDir(cardsDir)
			if dErr != nil {
				addIssue(LintIssue{
					Severity: "warning", Kind: "card_read_error",
					File:    filepath.Join("build", "cards"),
					Message: fmt.Sprintf("读取节卡片目录失败：%v", dErr),
				})
			}
		}
		if statErr == nil && st.IsDir() && dErr == nil && len(entries) > 0 {
			allCards, cErr := e.readCards(ctx)
			if cErr != nil {
				addIssue(LintIssue{
					Severity: "warning", Kind: "card_read_error",
					File:    filepath.Join("build", "cards"),
					Message: fmt.Sprintf("读取节卡片失败：%v", cErr),
				})
			} else {
				for _, card := range allCards {
					for _, cl := range card.Claims {
						if cl.VerificationStatus == model.ClaimUnverifiedAnchor ||
							cl.VerificationStatus == model.ClaimStanceMismatch ||
							cl.VerificationStatus == model.ClaimNeedsHumanReview {
							addIssue(LintIssue{
								Severity: "warning", Kind: "unverified_claim",
								File:     filepath.Join("build", "cards", card.BookID+".jsonl"),
								Message:  fmt.Sprintf("节 %s 存在待复核断言（%s）：%s", card.SectionID, cl.VerificationStatus, cl.Proposition),
								AnchorID: cl.AnchorID,
							})
						} else if e.Lib.WikiRules.RequireAnchorInClaim && cl.AnchorID == "" {
							addIssue(LintIssue{
								Severity: "warning", Kind: "unverified_claim",
								File:    filepath.Join("build", "cards", card.BookID+".jsonl"),
								Message: fmt.Sprintf("节 %s 存在缺少锚点的断言：%s", card.SectionID, cl.Proposition),
							})
						} else if len(e.Lib.WikiRules.StanceValues) > 0 && !slices.Contains(e.Lib.WikiRules.StanceValues, string(cl.AuthorStance)) {
							addIssue(LintIssue{
								Severity: "warning", Kind: "unverified_claim",
								File:     filepath.Join("build", "cards", card.BookID+".jsonl"),
								Message:  fmt.Sprintf("节 %s 断言立场 %q 不在 wiki.toml 允许列表内", card.SectionID, cl.AuthorStance),
								AnchorID: cl.AnchorID,
							})
						}
					}
				}
			}
		}
	}
	for _, pinned := range append(append([]string(nil), e.Lib.Pins.PinnedPages...), e.Lib.WikiRules.PinnedPages...) {
		pinned = strings.TrimSpace(pinned)
		if pinned != "" && !knownSlugs[pinned] {
			addIssue(LintIssue{
				Severity: "warning", Kind: "missing_pinned_page",
				File:    filepath.Join("curation", "pins.yaml"),
				Message: fmt.Sprintf("固定页面 %q 尚未生成", pinned),
			})
		}
	}
	if e.Meta != nil {
		if books, bErr := e.Meta.ListBooks(ctx); bErr == nil {
			for _, bk := range books {
				ancs, aErr := e.Meta.ListAnchorsByBook(ctx, bk.BookID)
				if aErr != nil {
					continue
				}
				for _, a := range ancs {
					if a.Status != model.AnchorActive {
						continue
					}
					if a.RevisionID != bk.ActiveRevID {
						addIssue(LintIssue{
							Severity: "error", Kind: "anchor_revision_mismatch",
							File:     filepath.Join("build", "anchors", bk.BookID+".jsonl"),
							Message:  fmt.Sprintf("活跃锚点 %s 修订 (%s) 与书目当前修订 (%s) 不一致", a.AnchorID, a.RevisionID, bk.ActiveRevID),
							AnchorID: a.AnchorID,
						})
					} else if _, blkErr := e.Meta.GetBlock(ctx, a.BlockID); blkErr != nil {
						addIssue(LintIssue{
							Severity: "error", Kind: "anchor_missing_block",
							File:     filepath.Join("build", "anchors", bk.BookID+".jsonl"),
							Message:  fmt.Sprintf("活跃锚点 %s 指向不存在的块 %s", a.AnchorID, a.BlockID),
							AnchorID: a.AnchorID,
						})
					}
				}
			}
		}
	}
	if e.Meta != nil {
		books, bErr := safeMeta(func() ([]model.Book, error) { return e.Meta.ListBooks(ctx) })
		if bErr == nil {
			for _, bk := range books {
				units, uErr := safeMeta(func() ([]model.EvidenceUnit, error) {
					return e.Meta.ListUnitsByBook(ctx, bk.BookID)
				})
				if uErr != nil {
					continue
				}
				for _, unit := range units {
					if unit.SupportLogic != "all" {
						continue
					}
					var required []model.EvidenceBind
					for _, bind := range unit.Evidence {
						if bind.Required {
							required = append(required, bind)
						}
					}
					if len(required) == 0 {
						required = unit.Evidence
					}
					if len(required) == 0 {
						addIssue(LintIssue{
							Severity: "warning", Kind: "unit_evidence_incomplete",
							File:    filepath.Join("build", "reading", unit.BookID),
							Message: fmt.Sprintf("证据单元 %s 要求全部证据支持（all），但未绑定任何原典证据", unit.ID),
						})
						continue
					}
					for _, bind := range required {
						problem := ""
						if bind.AnchorID != "" {
							a, exists, aErr := lookupAnchor(bind.AnchorID)
							if aErr != nil {
								return nil, aErr
							}
							if !exists {
								problem = "missing"
							} else if a.Status == model.AnchorOrphaned {
								problem = "orphaned"
							} else if a.Status == model.AnchorNeedsReview {
								problem = "needs_review"
							}
						}
						if problem == "" && bind.BlockID != "" {
							if _, blkErr := safeMeta(func() (*model.Block, error) {
								return e.Meta.GetBlock(ctx, bind.BlockID)
							}); blkErr != nil {
								problem = "missing_block"
							}
						}
						if problem == "" && bind.AnchorID == "" && bind.BlockID == "" && bind.QRefID == "" {
							problem = "missing_reference"
						}
						if problem != "" {
							addIssue(LintIssue{
								Severity: "warning", Kind: "unit_evidence_incomplete",
								File:     filepath.Join("build", "reading", unit.BookID),
								Message:  fmt.Sprintf("证据单元 %s 的必需证据 %s/%s 状态为 %s", unit.ID, bind.AnchorID, bind.BlockID, problem),
								AnchorID: bind.AnchorID,
							})
						}
					}
				}
			}
		}
	}
	if e.Lib != nil {
		if pending, pErr := ListPendingAlignments(e.Lib); pErr != nil {
			addIssue(LintIssue{
				Severity: "warning", Kind: "pending_alignment",
				File:    pendingAlignmentRel,
				Message: fmt.Sprintf("待对齐清单读取失败：%v", pErr),
			})
		} else if len(pending.BookIDs) > 0 {
			addIssue(LintIssue{
				Severity: "warning", Kind: "pending_alignment",
				File:    pendingAlignmentRel,
				Message: fmt.Sprintf("以下书目在局部构建中跳过了 S2/S3 全库对齐，待重新对齐：%s", strings.Join(pending.BookIDs, "、")),
			})
		}
		if _, _, _, cErr := library.LoadCuration(filepath.Join(e.Lib.Root, "curation")); cErr != nil {
			addIssue(LintIssue{
				Severity: "error", Kind: "curation_yaml_invalid",
				File:    filepath.Join("curation"),
				Message: fmt.Sprintf("策展配置文件校验失败：%v", cErr),
			})
		}
		if _, cErr := library.LoadCurationBooks(filepath.Join(e.Lib.Root, "curation")); cErr != nil {
			addIssue(LintIssue{
				Severity: "error", Kind: "curation_yaml_invalid",
				File:    filepath.Join("curation", "books.yaml"),
				Message: fmt.Sprintf("curation/books.yaml 解析失败：%v", cErr),
			})
		}
		if _, cErr := library.LoadCurationTaxonomy(filepath.Join(e.Lib.Root, "curation")); cErr != nil {
			addIssue(LintIssue{
				Severity: "error", Kind: "curation_yaml_invalid",
				File:    filepath.Join("curation", "taxonomy.yaml"),
				Message: fmt.Sprintf("curation/taxonomy.yaml 解析失败：%v", cErr),
			})
		}
	}
	if opts.Deep && len(citations) > 0 {
		if e.Provider == nil {
			return nil, errors.New("deep lint requires a model provider")
		}
		prompt := e.Lib.Prompts["lint_deep.md"]
		if strings.TrimSpace(prompt) == "" {
			return nil, errors.New("missing prompt lint_deep.md")
		}
		byAnchor := map[string][]lintCitation{}
		for _, c := range citations {
			if c.anchor == nil || c.anchor.Status != model.AnchorActive {
				continue
			}
			byAnchor[c.anchorID] = append(byAnchor[c.anchorID], c)
		}
		window := e.Lib.Config.Search.DefaultWindow
		if window <= 0 {
			window = 1
		}
		cfg := e.Lib.Config.LLM
		auditModel := cfg.AuditModel
		if auditModel == "" {
			auditModel = cfg.StrongModel
		}
		if auditModel == "" {
			auditModel = cfg.FastModel
		}
		gapsSeen := map[string]bool{}
		for _, id := range slices.Sorted(maps.Keys(byAnchor)) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			refs := byAnchor[id]
			a := refs[0].anchor
			win, err := e.Meta.GetAttributionWindow(ctx, a.BlockID, window)
			if err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					continue
				}
				return nil, err
			}
			if win == nil || !lintWindowHasContrast(win) {
				continue
			}
			var input strings.Builder
			fmt.Fprintf(&input, "锚点：[^%s]\n原文：%q\n\nWiki 引用位置：\n", a.AnchorID, a.Exact)
			for _, r := range refs {
				fmt.Fprintf(&input, "- %s:%d %s\n", r.file, r.line, r.text)
			}
			fmt.Fprintf(&input, "\n原典归因窗口：\n%s", lintRenderWindow(win))

			var audit deepAuditResponse
			if _, err := e.Provider.ChatJSON(ctx, llm.ChatRequest{
				Model:       auditModel,
				Temperature: cfg.Temperature,
				MaxTokens:   4096,
				Messages: []llm.Message{
					{Role: "system", Content: prompt + "\n" + deepLintFormat},
					{Role: "user", Content: input.String()},
				},
			}, &audit); err != nil {
				return nil, err
			}
			addedStance := false
			for _, iss := range audit.Issues {
				kind := strings.TrimSpace(iss.Kind)
				if kind == "" {
					kind = "stance_inversion"
				}
				severity := strings.ToLower(strings.TrimSpace(iss.Severity))
				if severity != "error" && severity != "warning" && severity != "info" {
					severity = "error"
				}
				file := iss.File
				if file == "" {
					file = refs[0].file
				}
				line := iss.Line
				if line == 0 {
					line = refs[0].line
				}
				anchorID := iss.AnchorID
				if anchorID == "" {
					anchorID = id
				}
				msg := firstNonEmptyString(iss.Message, iss.Explanation, audit.Message, audit.Explanation, "模型判定存在立场倒置")
				addIssue(LintIssue{
					Severity: severity, Kind: kind, File: file, Line: line,
					Message: msg, AnchorID: anchorID,
				})
				if kind == "stance_inversion" {
					addedStance = true
				}
			}
			if audit.StanceInversion && !addedStance {
				msg := firstNonEmptyString(audit.Message, audit.Explanation, "模型判定存在立场倒置")
				addIssue(LintIssue{
					Severity: "error", Kind: "stance_inversion",
					File: refs[0].file, Line: refs[0].line,
					Message: msg, AnchorID: id,
				})
			}
			for _, gap := range audit.CoverageGaps {
				gap = strings.TrimSpace(gap)
				if gap != "" && !gapsSeen[gap] {
					gapsSeen[gap] = true
					report.CoverageGaps = append(report.CoverageGaps, gap)
				}
			}
		}
	}
	if opts.Counterfactual {
		if err := e.runCounterfactualAudit(ctx, pages, report); err != nil {
			return nil, err
		}
	}
	return report, nil
}

func lintSkipPage(rel string) bool {
	base := filepath.Base(filepath.ToSlash(rel))
	return base == "index.md" || base == "log.md"
}

func lintHasFootnoteDefinition(line string) bool {
	return reLintAnyFootnote.MatchString(line)
}

func extractFootnoteQuote(def string) (string, bool) {
	s := strings.TrimRight(def, " \t\r\n")
	if strings.HasSuffix(s, `"`) {
		if idx := strings.Index(s, `"`); idx >= 0 && idx < len(s)-1 {
			return s[idx+1 : len(s)-1], true
		}
	}
	if strings.HasSuffix(s, "”") {
		if idx := strings.Index(s, "“"); idx >= 0 && idx+len("“") < len(s)-len("”") {
			return s[idx+len("“") : len(s)-len("”")], true
		}
	}
	return "", false
}

func quoteMatchesAnchor(quoted, exact string) bool {
	if quoted == exact {
		return true
	}
	q1, _ := anchor.Normalize(quoted)
	q2, _ := anchor.Normalize(exact)
	return q1 == q2
}

var lintMetaPrefixes = []string{
	"以下", "本页", "本库", "当前库中", "注：", "说明：",
	"名称：", "出处：", "方法论说明：",
	"名称**：", "出处**：", "说明**：", "方法论说明**：",
}

var lintMetaPhrases = []string{
	"以下直接引用", "以下界定均据", "以下内容均据", "不作外部补白", "库中空白",
}

func lintIsClaimLine(s string) bool {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "**") && strings.HasSuffix(s, "**") {
		return false
	}
	s = strings.TrimLeft(s, ">*-+_ \t")
	if strings.HasPrefix(s, "[[") && strings.HasSuffix(s, "]]") && !strings.Contains(s, "。") {
		return false
	}
	if utf8.RuneCountInString(s) <= 25 || strings.HasSuffix(s, ":") || strings.HasSuffix(s, "：") || strings.HasPrefix(s, "#") {
		return false
	}
	for _, prefix := range lintMetaPrefixes {
		if strings.HasPrefix(s, prefix) {
			return false
		}
	}
	for _, phrase := range lintMetaPhrases {
		if strings.Contains(s, phrase) {
			return false
		}
	}
	return strings.IndexFunc(s, func(r rune) bool {
		return unicode.IsLetter(r) || unicode.IsDigit(r)
	}) >= 0
}

func conceptReferenced(c model.Concept, pages []model.WikiPage) bool {
	for _, p := range pages {
		if p.RelPath == "index.md" || p.Slug == "index" || p.Slug == c.ConceptID {
			continue
		}
		if slices.Contains(p.Frontmatter.Concepts, c.ConceptID) ||
			slices.Contains(p.WikiLinks, c.ConceptID) ||
			strings.Contains(p.Body, c.ConceptID) {
			return true
		}
		if c.Canonical != "" && strings.Contains(p.Body, c.Canonical) {
			return true
		}
		for _, alias := range c.Aliases {
			if alias != "" && strings.Contains(p.Body, alias) {
				return true
			}
		}
	}
	return false
}

func lintWindowHasContrast(w *storage.AttributionWindow) bool {
	parts := []string{w.Book.Title, w.Target.RawText, w.Target.NormText}
	for _, b := range w.Before {
		parts = append(parts, b.RawText, b.NormText)
	}
	for _, b := range w.After {
		parts = append(parts, b.RawText, b.NormText)
	}
	for _, b := range w.Footnotes {
		parts = append(parts, b.RawText, b.NormText)
	}
	text := strings.ToLower(strings.Join(parts, "\n"))
	for _, marker := range lintContrastMarkers {
		if strings.Contains(text, strings.ToLower(marker)) {
			return true
		}
	}
	return false
}

func lintRenderWindow(w *storage.AttributionWindow) string {
	var b strings.Builder
	fmt.Fprintf(&b, "《%s》 %s\n", w.Book.Title, strings.Join(w.Section.HeadingPath, " / "))
	for _, blk := range w.Before {
		fmt.Fprintf(&b, "%s\n", blk.RawText)
	}
	fmt.Fprintf(&b, ">> %s\n", w.Target.RawText)
	for _, blk := range w.After {
		fmt.Fprintf(&b, "%s\n", blk.RawText)
	}
	for _, blk := range w.Footnotes {
		fmt.Fprintf(&b, "注：%s\n", blk.RawText)
	}
	return b.String()
}

func firstNonEmptyString(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
