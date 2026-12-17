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

// HealthViewState holds Build, VectorSpace, and Lint diagnostic state.
type HealthViewState struct {
	BuildMode     string // "preview" | "full"
	BudgetUSD     string
	Building      bool
	BuildStage    string
	BuildProgress float32
	BuildSummary  string
	VectorOK      bool
	VectorMessage string
	LintRunning   bool
	LintSummary   string
	LintIssues    []LintIssueItem
}

// HealthActions wires Build, Reindex, and Lint controls to the app controller.
type HealthActions struct {
	OnRunBuild   func(mode, budgetUSD string, dryRun bool)
	OnReindex    func()
	OnRunLint    func()
	OnOpenWiki   func(slug string)
	OnOpenAnchor func(anchorID string)
}

// RenderHealth renders the Build & Health Diagnostics Center.
func RenderHealth(c v.C, tok Tokens, st *HealthViewState, act HealthActions) {
	if st.BuildMode == "" {
		st.BuildMode = "preview"
	}

	v.Column(c).Gap(12).Pad(16).Grow(1).Children(func() {
		v.Text(c, "体检与编译控制台").FontSize(18).Bold().Color(tok.Text)

		v.Column(c).Background(tok.Card).Border(1, tok.BorderSub).Radius(tok.Radius).PadX(18).PadY(16).Gap(10).Children(func() {
			v.Row(c).Items(v.Center).Children(func() {
				v.Text(c, "知识编译流水线 (S1 → S4)").FontSize(15).Bold().Color(tok.Text).Grow(1)
				Pill(c, "支持预算上限与 Dry-Run", tok.CardAlt, tok.TextMuted)
			})
			v.Row(c).Gap(8).Items(v.Center).Children(func() {
				v.Choice(c, &st.BuildMode, []string{"preview", "full"}, func(m string) string {
					if m == "full" {
						return "全量编译 (Full)"
					}
					return "快速预览 (Preview)"
				})
				v.TextField(c, &st.BudgetUSD, "", "预算上限 USD (可选)").Width(160)
				if v.Button(c, "Dry-Run 预估").Small().Ghost().Disabled(st.Building).Clicked() && act.OnRunBuild != nil && !st.Building {
					act.OnRunBuild(st.BuildMode, st.BudgetUSD, true)
				}
				if v.Button(c, "开始编译").Small().Disabled(st.Building).Clicked() && act.OnRunBuild != nil && !st.Building {
					act.OnRunBuild(st.BuildMode, st.BudgetUSD, false)
				}
			})
			v.Progress(c, st.BuildProgress)
			v.Wrap(c, orDefault(st.BuildStage, orDefault(st.BuildSummary, "就绪：可先运行 Dry-Run 估算 Token 与费用。"))).FontSize(12).Color(tok.TextMuted)
		})

		vecBadgeBg, vecBadgeFg := tok.GreenSoft, tok.Green
		vecStatus := "向量空间一致"
		if !st.VectorOK {
			vecBadgeBg, vecBadgeFg = tok.AmberSoft, tok.Amber
			vecStatus = "需要检查或重建"
		}
		v.Row(c).Background(tok.Card).Border(1, tok.BorderSub).Radius(tok.Radius).PadX(18).PadY(16).Gap(12).Items(v.Center).Children(func() {
			v.Column(c).Gap(4).Grow(1).Children(func() {
				v.Row(c).Gap(8).Items(v.Center).Children(func() {
					v.Text(c, "向量检索与索引状态").FontSize(14).Bold().Color(tok.Text)
					Pill(c, vecStatus, vecBadgeBg, vecBadgeFg)
				})
				v.Wrap(c, orDefault(st.VectorMessage, "Embedding 模型维度与本地索引校验正常。")).FontSize(12).Color(tok.TextMuted)
			})
			if v.Button(c, "重建向量索引 (Reindex)").Small().Secondary().Clicked() && act.OnReindex != nil {
				act.OnReindex()
			}
		})

		v.Column(c).Background(tok.Card).Border(1, tok.BorderSub).Radius(tok.Radius).PadX(18).PadY(16).Gap(8).Grow(1).Children(func() {
			v.Row(c).Gap(8).Items(v.Center).Children(func() {
				v.Text(c, "全库一致性体检 (Lint)").FontSize(14).Bold().Color(tok.Text).Grow(1)
				Pill(c, fmt.Sprintf("%d 项待处理", len(st.LintIssues)), tok.CardAlt, tok.TextMuted)
				if v.Button(c, "运行全库体检").Small().Disabled(st.LintRunning).Clicked() && act.OnRunLint != nil && !st.LintRunning {
					act.OnRunLint()
				}
			})
			if strings.TrimSpace(st.LintSummary) != "" {
				v.Text(c, strings.TrimSpace(st.LintSummary)).FontSize(12).Color(tok.TextMuted)
			}
			v.Scroll(c).Grow(1).Children(func() {
				v.Column(c).Gap(6).Children(func() {
					if len(st.LintIssues) == 0 {
						v.Wrap(c, orDefault(st.LintSummary, "尚未发现坏死锚点或孤立页面，点击「运行全库体检」开始检查。")).FontSize(12).Color(tok.TextMuted)
						return
					}
					for i, is := range st.LintIssues {
						item := is
						bBg, bFg := tok.AmberSoft, tok.Amber
						if item.Kind == "broken_anchor" {
							bBg, bFg = tok.RedSoft, tok.Red
						}
						v.Row(c.KeyInt(i)).Background(tok.Surface).Border(1, tok.BorderSub).Radius(6).PadX(10).PadY(8).Gap(8).Items(v.Center).Children(func() {
							Pill(c, TruncateLabel(item.Kind, 14), bBg, bFg)
							v.Column(c).Gap(2).Grow(1).Children(func() {
								v.Text(c, TruncateLabel(item.Target, 32)).FontSize(12).Bold().Color(tok.Text)
								v.Wrap(c, item.Message).FontSize(11).Color(tok.TextMuted)
							})
							if item.Slug != "" {
								if v.Button(c, "打开 Wiki").Small().Ghost().Clicked() && act.OnOpenWiki != nil {
									act.OnOpenWiki(item.Slug)
								}
							} else if item.Anchor != "" {
								if v.Button(c, "核对引文").Small().Ghost().Clicked() && act.OnOpenAnchor != nil {
									act.OnOpenAnchor(item.Anchor)
								}
							}
						})
					}
				})
			})
		})
	})
}
