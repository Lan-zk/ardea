package views

import (
	"fmt"
	"strings"

	"github.com/vivaui/viva/gfx"
	v "github.com/vivaui/viva/ui"
)

// SearchHitItem is one grouped full-text discovery result.
type SearchHitItem struct {
	Kind      string // "passage" | "wiki" | "book" | "thread" | "output" | "annotation"
	ID        string
	Title     string
	Subtitle  string
	Snippet   string
	BookID    string
	SectionID string
	BlockID   string
	AnchorID  string
	Slug      string
	ThreadID  string
	OutputID  string
}

// SearchViewState holds the dedicated grouped full-text discovery view state.
type SearchViewState struct {
	Query        string
	LastQuery    string
	SearchExpand bool
	Filter       string // "all" | "passage" | "wiki" | "book" | "workspace" | "annotation"
	ScopeLabel   string
	ScopeActive  bool
	Hits         []SearchHitItem
	Message      string
	Searching    bool
}

// SearchActions wires discovery view events to the app controller.
type SearchActions struct {
	OnSearch     func(query string)
	OnOpenHit    func(hit SearchHitItem)
	OnPinHit     func(hit SearchHitItem)
	OnClearScope func()
}

var searchFilters = []struct {
	Key   string
	Label string
}{
	{"all", "全部"},
	{"passage", "原典段落"},
	{"wiki", "Wiki"},
	{"book", "书目"},
	{"workspace", "问答与产出"},
	{"annotation", "批注"},
}

func searchHitMatchesFilter(kind, filter string) bool {
	switch filter {
	case "", "all":
		return true
	case "passage":
		return kind == "passage"
	case "wiki":
		return kind == "wiki"
	case "book":
		return kind == "book"
	case "workspace":
		return kind == "thread" || kind == "output"
	case "annotation":
		return kind == "annotation"
	default:
		return true
	}
}

func searchHitKindLabel(kind string) string {
	switch kind {
	case "passage":
		return "原典段落"
	case "wiki":
		return "Wiki"
	case "book":
		return "书目"
	case "thread":
		return "问答"
	case "output":
		return "产出"
	case "annotation":
		return "批注"
	default:
		return kind
	}
}

func searchHitActionLabel(kind string) string {
	switch kind {
	case "wiki":
		return "打开 Wiki"
	case "book":
		return "打开书籍"
	case "thread":
		return "打开问答"
	case "output":
		return "打开产出"
	case "annotation":
		return "定位原文"
	default:
		return "定位原典"
	}
}

// RenderSearch renders the grouped full-text discovery view opened from Cmd/Ctrl+K.
func RenderSearch(tok Tokens, st *SearchViewState, act SearchActions) {
	if st.Filter == "" {
		st.Filter = "all"
	}
	filtered := make([]SearchHitItem, 0, len(st.Hits))
	for _, h := range st.Hits {
		if searchHitMatchesFilter(h.Kind, st.Filter) {
			filtered = append(filtered, h)
		}
	}

	scopeText := "全部藏书"
	if st.ScopeActive {
		scopeText = "当前筛选：" + orDefault(st.ScopeLabel, "当前范围")
	}

	v.Scroll().Grow(1).FillHeight().Children(func() {
		v.Column().FillWidth().Items(v.Center).Children(func() {
			v.Column().MaxWidth(920).FillWidth().PadX(28).PadY(22).Gap(12).Children(func() {
				v.Row().Gap(8).Items(v.Center).Children(func() {
					v.Icon(IconSearch).Size(18, 18).Color(tok.AccentText)
					v.Text("全文发现").FontSize(22).Weight(gfx.WeightSemibold).Color(tok.Text)
					Pill(scopeText, tok.CardAlt, tok.TextMuted)
					if st.ScopeActive {
						if v.Button("清除范围").XSmall().Ghost().Clicked() && act.OnClearScope != nil {
							act.OnClearScope()
						}
					}
					v.Spacer()
					if st.Searching {
						Pill("正在检索…", tok.WarnBg, tok.WarnFg)
					} else if strings.TrimSpace(st.Query) != "" {
						Pill(fmt.Sprintf("%d 条结果", len(st.Hits)), tok.AccentSoft, tok.AccentText)
					}
				})

				searchBar := v.Row().Background(tok.Paper).Border(1, tok.BorderSub).Radius(14).PadX(14).PadY(10).Gap(8).Items(v.Center).Shadow(gfx.ShadowXS)
				searchBar.Draw(func(d *v.DrawContext) {
					if d != nil && d.Rect.Width > 28 {
						d.Canvas.Rounded(gfx.Rect{X: d.Rect.X + 14, Y: d.Rect.Y + 1, Width: d.Rect.Width - 28, Height: 1}, 0.5, tok.BorderSpec.WithAlpha(0.75))
					}
				})
				searchBar.Children(func() {
					v.Icon(IconSearch).Size(14, 14).Color(tok.TextFaint)
					field := v.TextField(&st.Query, "全文搜索", "检索原典段落、Wiki、书目、问答与批注...").Grow(1)
					entered := field.Submitted()
					edited := field.Changed()
					queryNow := strings.TrimSpace(st.Query)
					if (entered || (!st.SearchExpand && edited && queryNow != st.LastQuery)) && act.OnSearch != nil {
						act.OnSearch(queryNow)
					}
					expandBg, expandFg, expandBd := tok.CardAlt, tok.TextMuted, tok.BorderSub
					if st.SearchExpand {
						expandBg, expandFg, expandBd = tok.AccentSoft, tok.AccentText, tok.Accent
					}
					expandChip := Interactive(tok, v.Row().Background(expandBg).Border(1, expandBd).Radius(9).PadX(9).PadY(4).Items(v.Center).Hit(v.ID(), "AI 扩词")).Children(func() {
						t := v.Text("AI 扩词").FontSize(11.5).Color(expandFg)
						if st.SearchExpand {
							t.Weight(gfx.WeightSemibold)
						}
					})
					if expandChip.Clicked() {
						st.SearchExpand = !st.SearchExpand
						if queryNow != "" && act.OnSearch != nil {
							act.OnSearch(queryNow)
						}
					}
					if v.Button("搜索").Small().Secondary().Clicked() && act.OnSearch != nil {
						act.OnSearch(strings.TrimSpace(st.Query))
					}
				})

				v.Flow().Gap(6).Items(v.Center).Children(func() {
					for _, f := range searchFilters {
						flt := f
						active := st.Filter == flt.Key
						bg, fg, bd := tok.CardAlt, tok.TextMuted, tok.BorderSub
						if active {
							bg, fg, bd = tok.AccentSoft, tok.AccentText, tok.Accent
						}
						v.Key("search-filter:" + flt.Key)
						chip := Interactive(tok, v.Row().Background(bg).Border(1, bd).Radius(999).PadX(10).PadY(4).Items(v.Center).Hit(v.ID(), flt.Label)).Children(func() {
							t := v.Text(flt.Label).FontSize(11.5).Color(fg)
							if active {
								t.Weight(gfx.WeightSemibold)
							}
						})
						if chip.Clicked() {
							st.Filter = flt.Key
						}
					}
				})

				if strings.TrimSpace(st.Message) != "" {
					v.Wrap(st.Message).FontSize(11.5).Color(tok.WarnFg)
				}
				if strings.TrimSpace(st.Query) == "" {
					v.Column().Background(tok.CardAlt).Border(1, tok.BorderSub).Radius(14).Pad(18).Children(func() {
						v.Wrap("输入关键词后按 Enter，即可分组检索原典段落、Wiki、书目、问答产出与批注；也可在命令面板任意非匹配查询上按 Enter 直接进入本页。").FontSize(12).Color(tok.TextMuted)
					})
					return
				}
				if len(filtered) == 0 {
					v.Column().Background(tok.CardAlt).Border(1, tok.BorderSub).Radius(14).Pad(18).Children(func() {
						msg := "当前筛选下没有匹配结果，可切换上方筛选标签查看其他分组。"
						if len(st.Hits) == 0 {
							msg = "没有找到匹配内容，请尝试其他关键词或清除专注范围。"
						}
						v.Wrap(msg).FontSize(12).Color(tok.TextMuted)
					})
					return
				}

				for hi, h := range filtered {
					hit := h
					hitLabel := orDefault(hit.Title, hit.ID)
					v.Key("search-hit:" + fmt.Sprintf("%d", hi))
					kBg, kFg := tok.CardAlt, tok.TextMuted
					switch hit.Kind {
					case "passage":
						kBg, kFg = tok.DirectBg, tok.DirectFg
					case "wiki":
						kBg, kFg = tok.AccentSoft, tok.AccentText
					case "annotation":
						kBg, kFg = tok.WarnBg, tok.WarnFg
					case "thread", "output":
						kBg, kFg = tok.SynthBg, tok.SynthFg
					}
					card := v.Column().Background(tok.Paper).Border(1, tok.BorderSub).Radius(14).PadX(16).PadY(12).Gap(5).Shadow(gfx.ShadowXS).Hit(v.ID(), hitLabel).TransitionWith(MotionMicro).Hover(v.Look{}.Background(tok.Elevated)).Focus(v.Look{}.Ring(2, tok.Accent.WithAlpha(0.4))).Children(func() {
						v.Row().Gap(8).Items(v.Center).Children(func() {
							Pill(searchHitKindLabel(hit.Kind), kBg, kFg)
							v.Text(TruncateLabel(hitLabel, 44)).FontSize(13).Bold().Color(tok.Text).Grow(1).Ellipsis()
							if strings.TrimSpace(hit.Subtitle) != "" {
								v.Text(TruncateLabel(hit.Subtitle, 28)).FontSize(11).Color(tok.TextFaint).Shrink(1).Ellipsis()
							}
						})
						if strings.TrimSpace(hit.Snippet) != "" {
							v.Wrap(strings.TrimSpace(hit.Snippet)).FontSize(12).Color(tok.TextMuted)
						}
						v.Row().Gap(6).Items(v.Center).Children(func() {
							v.Spacer()
							if (hit.Kind == "passage" || strings.TrimSpace(hit.BlockID) != "") && act.OnPinHit != nil {
								if v.Button("钉入证据板").XSmall().Ghost().Clicked() {
									act.OnPinHit(hit)
								}
							}
							actionLbl := searchHitActionLabel(hit.Kind)
							if v.Button(actionLbl).XSmall().Outline().Clicked() && act.OnOpenHit != nil {
								act.OnOpenHit(hit)
							}
						})
					})
					if card.Clicked() && act.OnOpenHit != nil {
						act.OnOpenHit(hit)
					}
				}
			})
		})
	})
}
