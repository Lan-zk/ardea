package views

import (
	"fmt"
	"strings"

	v "github.com/vivaui/viva/ui"
)

// LintIssueItem represents one diagnostic finding from pipeline.Lint.
type LintIssueItem struct {
	Kind    string // "broken_anchor" | "needs_review" | "orphan" | "unlinked"
	Target  string
	Message string
	Slug    string
	Anchor  string
}

// HealthReviewItem is one needs_review anchor shown in the batch curation queue.
type HealthReviewItem struct {
	AnchorID         string
	BookID           string
	BookTitle        string
	SectionID        string
	Exact            string
	CandidateExact   string
	CandidateBlockID string
	Note             string
}

// CurationReviewItem is one alias/merge rule shown in the curation review list.
type CurationReviewItem struct {
	Kind   string // "alias" | "merge" | "do_not_merge" | "disambiguate"
	Title  string
	Detail string
}

// UnmatchedWorkItem is a frequently cited external work missing from the library.
type UnmatchedWorkItem struct {
	Surface      string
	BookCount    int
	MentionCount int
	SampleBooks  []string
}

// HealthViewState holds Build, VectorSpace, and Lint diagnostic state.
type HealthViewState struct {
	BookCount          int
	WikiCount          int
	BuildMode          string // "preview" | "full"
	BudgetUSD          string
	Building           bool
	BuildStage         string
	BuildProgress      float32
	BuildSummary       string
	VectorOK           bool
	VectorMessage      string
	LintRunning        bool
	LintSummary        string
	LintIssues         []LintIssueItem
	ReviewItems        []HealthReviewItem
	CurationItems      []CurationReviewItem
	UnmatchedWorks     []UnmatchedWorkItem
	UnmatchedCollapsed bool
}

// HealthActions wires Build, Reindex, and Lint controls to the app controller.
type HealthActions struct {
	OnRunBuild      func(mode, budgetUSD string, dryRun bool)
	OnReindex       func()
	OnRunLint       func()
	OnOpenWiki      func(slug string)
	OnOpenAnchor    func(anchorID string)
	OnResolveReview func(anchorID string, accept bool)
	OnJumpReview    func(anchorID string)
}

// RenderHealth renders the Build & Health Diagnostics Center.
func RenderHealth(tok Tokens, st *HealthViewState, act HealthActions) {
	if st.BuildMode == "" {
		st.BuildMode = "preview"
	}

	v.Scroll().Grow(1).FillHeight().Background(tok.Bg).Children(func() {
		v.Column().Gap(14).PadX(28).PadY(22).MaxWidth(840).Children(func() {
			v.Row().Items(v.Center).Gap(10).Children(func() {
				v.Text("体检与编译控制台").FontSize(19).Bold().Color(tok.Text).Grow(1)
				Pill(fmt.Sprintf("%d 本书 · %d Wiki", st.BookCount, st.WikiCount), tok.CardAlt, tok.TextMuted)
			})

			v.Column().Background(tok.Card).Border(1, tok.Border).Radius(10).Pad(18).Gap(10).Children(func() {
				v.Row().Items(v.Center).Children(func() {
					v.Text("知识编译").FontSize(14.5).Bold().Color(tok.Text).Grow(1)
					Pill("支持预算上限", tok.CardAlt, tok.TextMuted)
				})
				v.Row().Gap(8).Items(v.Center).Children(func() {
					v.Choice(&st.BuildMode, []string{"preview", "full"}, func(m string) string {
						if m == "full" {
							return "全量编译"
						}
						return "快速预览"
					})
					v.TextField(&st.BudgetUSD, "", "预算上限 USD (可选)").Width(160)
					if v.Button("预估费用").Small().Outline().Disabled(st.Building).Clicked() && act.OnRunBuild != nil && !st.Building {
						act.OnRunBuild(st.BuildMode, st.BudgetUSD, true)
					}
					if v.Button("开始编译").Small().Disabled(st.Building).Clicked() && act.OnRunBuild != nil && !st.Building {
						act.OnRunBuild(st.BuildMode, st.BudgetUSD, false)
					}
				})
				v.Progress(st.BuildProgress)
				v.Wrap(orDefault(st.BuildStage, orDefault(st.BuildSummary, "就绪"))).FontSize(12).Color(tok.TextMuted)
			})

			vecBadgeBg, vecBadgeFg := tok.DirectBg, tok.DirectFg
			vecStatus := "向量空间一致"
			if !st.VectorOK {
				vecBadgeBg, vecBadgeFg = tok.WarnBg, tok.WarnFg
				vecStatus = "需要重建索引"
			}
			v.Row().Background(tok.Card).Border(1, tok.Border).Radius(10).Pad(18).Gap(12).Items(v.Center).Children(func() {
				v.Column().Gap(4).Grow(1).Children(func() {
					v.Row().Gap(8).Items(v.Center).Children(func() {
						v.Text("向量检索与索引状态").FontSize(14).Bold().Color(tok.Text)
						Pill(vecStatus, vecBadgeBg, vecBadgeFg)
					})
					v.Wrap(orDefault(st.VectorMessage, "向量模型维度与本地索引校验正常。")).FontSize(12).Color(tok.TextMuted)
				})
				if v.Button("重建索引").Small().Outline().Clicked() && act.OnReindex != nil {
					act.OnReindex()
				}
			})

			v.Column().Background(tok.Card).Border(1, tok.Border).Radius(10).Pad(18).Gap(10).Children(func() {
				v.Row().Gap(8).Items(v.Center).Children(func() {
					v.Text("全库一致性体检").FontSize(14).Bold().Color(tok.Text).Grow(1)
					Pill(fmt.Sprintf("%d 项待处理", len(st.LintIssues)), tok.CardAlt, tok.TextMuted)
					if v.Button("运行全库体检").Small().Disabled(st.LintRunning).Clicked() && act.OnRunLint != nil && !st.LintRunning {
						act.OnRunLint()
					}
				})
				if strings.TrimSpace(st.LintSummary) != "" {
					v.Text(strings.TrimSpace(st.LintSummary)).FontSize(12).Color(tok.TextMuted)
				}
				if len(st.LintIssues) == 0 {
					v.Wrap(orDefault(st.LintSummary, "尚未发现失效引文或孤立页面，点击「运行全库体检」开始检查。")).FontSize(12).Color(tok.TextMuted)
					return
				}
				for i, is := range st.LintIssues {
					item := is
					bBg, bFg := tok.WarnBg, tok.WarnFg
					if item.Kind == "broken_anchor" {
						bBg, bFg = tok.DangerBg, tok.DangerFg
					}
					v.KeyInt(i)
					v.Row().Background(tok.CardAlt).Border(1, tok.BorderSub).Radius(7).PadX(12).PadY(8).Gap(8).Items(v.Center).Children(func() {
						Pill(lintKindLabel(item.Kind), bBg, bFg)
						v.Column().Gap(2).Grow(1).Children(func() {
							v.Text(TruncateLabel(item.Target, 32)).FontSize(12).Bold().Color(tok.Text)
							v.Wrap(item.Message).FontSize(11).Color(tok.TextMuted)
						})
						if item.Slug != "" {
							if v.Button("打开 Wiki").Small().Ghost().Clicked() && act.OnOpenWiki != nil {
								act.OnOpenWiki(item.Slug)
							}
						}
						if item.Anchor != "" {
							if v.Button("核对引文").Small().Ghost().Clicked() && act.OnOpenAnchor != nil {
								act.OnOpenAnchor(item.Anchor)
							}
						}
					})
				}
			})
			v.Column().Background(tok.Card).Border(1, tok.Border).Radius(10).Pad(18).Gap(10).Children(func() {
				v.Row().Gap(8).Items(v.Center).Children(func() {
					v.Text("待复核锚点队列").FontSize(14).Bold().Color(tok.Text).Grow(1)
					rBg, rFg := tok.CardAlt, tok.TextMuted
					if len(st.ReviewItems) > 0 {
						rBg, rFg = tok.WarnBg, tok.WarnFg
					}
					Pill(fmt.Sprintf("%d 项待复核", len(st.ReviewItems)), rBg, rFg)
				})
				if len(st.ReviewItems) == 0 {
					v.Wrap("当前没有 needs_review 锚点。迁移或重解析后可在此批量接受、拒绝或跳转精读。").FontSize(12).Color(tok.TextMuted)
					return
				}
				for _, ri := range st.ReviewItems {
					item := ri
					v.Key("review:" + item.AnchorID)
					v.Row().Background(tok.CardAlt).Border(1, tok.BorderSub).Radius(8).PadX(12).PadY(9).Gap(8).Items(v.Center).Children(func() {
						Pill("待复核", tok.WarnBg, tok.WarnFg)
						v.Column().Gap(2).Grow(1).Shrink(1).Width(0).Children(func() {
							title := orDefault(item.BookTitle, item.BookID) + " · " + item.AnchorID
							v.Text(TruncateLabel(title, 42)).FontSize(12).Bold().Color(tok.Text).Ellipsis()
							if strings.TrimSpace(item.Exact) != "" {
								v.Wrap("原摘录：" + TruncateLabel(item.Exact, 100)).FontSize(11).Color(tok.TextMuted)
							}
							if strings.TrimSpace(item.CandidateExact) != "" {
								v.Wrap("候选新版：" + TruncateLabel(item.CandidateExact, 100)).FontSize(11).Color(tok.AccentText)
							}
							if strings.TrimSpace(item.Note) != "" {
								v.Text(TruncateLabel(item.Note, 80)).FontSize(10.5).Color(tok.TextFaint)
							}
						})
						var jumpLbl = "跳转精读"
						if v.Button(jumpLbl).XSmall().Outline().Clicked() && act.OnJumpReview != nil {
							act.OnJumpReview(item.AnchorID)
						}
						if v.Button("接受").XSmall().Secondary().Clicked() && act.OnResolveReview != nil {
							act.OnResolveReview(item.AnchorID, true)
						}
						if v.Button("拒绝").XSmall().DangerOutline().Clicked() && act.OnResolveReview != nil {
							act.OnResolveReview(item.AnchorID, false)
						}
					})
				}
			})

			v.Column().Background(tok.Card).Border(1, tok.Border).Radius(10).Pad(18).Gap(10).Children(func() {
				v.Row().Gap(8).Items(v.Center).Children(func() {
					v.Text("别名与合并审校").FontSize(14).Bold().Color(tok.Text).Grow(1)
					Pill(fmt.Sprintf("%d 条规则", len(st.CurationItems)), tok.CardAlt, tok.TextMuted)
				})
				if len(st.CurationItems) == 0 {
					v.Wrap("尚无 curation 别名或合并规则。可在知识地图节点右键添加合并规则，或维护 curation/aliases.yaml 与 merges.yaml。").FontSize(12).Color(tok.TextMuted)
					return
				}
				for i, ci := range st.CurationItems {
					item := ci
					kBg, kFg := tok.CardAlt, tok.TextMuted
					switch item.Kind {
					case "merge":
						kBg, kFg = tok.SynthBg, tok.SynthFg
					case "do_not_merge":
						kBg, kFg = tok.WarnBg, tok.WarnFg
					case "alias":
						kBg, kFg = tok.AccentSoft, tok.AccentText
					}
					v.Key("curation:" + fmt.Sprintf("%d", i))
					v.Row().Background(tok.CardAlt).Border(1, tok.BorderSub).Radius(7).PadX(12).PadY(8).Gap(8).Items(v.Center).Children(func() {
						Pill(curationKindLabel(item.Kind), kBg, kFg)
						v.Column().Gap(2).Grow(1).Shrink(1).Children(func() {
							v.Text(TruncateLabel(item.Title, 40)).FontSize(12).Bold().Color(tok.Text).Ellipsis()
							if strings.TrimSpace(item.Detail) != "" {
								v.Wrap(item.Detail).FontSize(11).Color(tok.TextMuted)
							}
						})
					})
				}
			})

			v.Column().Background(tok.Card).Border(1, tok.Border).Radius(10).Pad(18).Gap(10).Children(func() {
				v.Row().Gap(8).Items(v.Center).Children(func() {
					v.Text("库外高频引用著作").FontSize(14).Bold().Color(tok.Text).Grow(1)
					Pill(fmt.Sprintf("%d 部未入库", len(st.UnmatchedWorks)), tok.CardAlt, tok.TextMuted)
					toggle := "收起"
					if st.UnmatchedCollapsed {
						toggle = "展开"
					}
					if v.Button(toggle).XSmall().Ghost().Clicked() {
						st.UnmatchedCollapsed = !st.UnmatchedCollapsed
					}
				})
				if st.UnmatchedCollapsed {
					return
				}
				if len(st.UnmatchedWorks) == 0 {
					v.Wrap("当前书库的章节卡片中暂未发现跨书高频提及但尚未入库的外部著作。").FontSize(12).Color(tok.TextMuted)
					return
				}
				for i, uw := range st.UnmatchedWorks {
					item := uw
					v.Key("unmatched:" + fmt.Sprintf("%d", i))
					v.Row().Background(tok.CardAlt).Border(1, tok.BorderSub).Radius(7).PadX(12).PadY(8).Gap(8).Items(v.Center).Children(func() {
						Pill(fmt.Sprintf("%d 本书 · %d 次提及", item.BookCount, item.MentionCount), tok.WarnBg, tok.WarnFg)
						v.Column().Gap(2).Grow(1).Shrink(1).Children(func() {
							v.Text(TruncateLabel(item.Surface, 40)).FontSize(12).Bold().Color(tok.Text).Ellipsis()
							if len(item.SampleBooks) > 0 {
								v.Wrap("提及书目：" + strings.Join(item.SampleBooks, "、")).FontSize(11).Color(tok.TextMuted)
							}
						})
					})
				}
			})
		})
	})
}

func curationKindLabel(kind string) string {
	switch kind {
	case "alias":
		return "别名"
	case "merge":
		return "强制合并"
	case "do_not_merge":
		return "禁止合并"
	case "disambiguate":
		return "消歧"
	default:
		return kind
	}
}

func lintKindLabel(kind string) string {
	switch kind {
	case "broken_anchor":
		return "失效锚点"
	case "needs_review":
		return "待复核"
	case "uncited_claim":
		return "缺引文"
	case "missing_section":
		return "缺章节"
	case "stale_anchor":
		return "旧锚点"
	case "orphan":
		return "孤立页"
	case "unlinked":
		return "无反链"
	default:
		return TruncateLabel(kind, 14)
	}
}
