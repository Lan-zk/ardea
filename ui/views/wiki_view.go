package views

import (
	"strings"

	"github.com/vivaui/viva/gfx"
	v "github.com/vivaui/viva/ui"
)

// WikiItem summarizes a Wiki page for the left multi-type directory inside the Wiki space.
type WikiItem struct {
	Slug      string
	Title     string
	PageType  string
	Summary   string
	Status    string // "active" | "needs_review" | "preview"
	Locked    bool
	CiteCount int
}

// WikiParagraph represents one structured semantic block inside a Wiki page.
type WikiParagraph struct {
	Kind    string // "consensus" | "contrast" | "neutral"
	Heading string
	Text    string
	Cites   []string
}

// WikiViewState holds the state of the standalone 2-column Wiki knowledge base.
type WikiViewState struct {
	FilterQuery string
	TypeFilter  string // "all" | "concept" | "topic" | "person" | "place" | "event" | "claim"
	Items       []WikiItem

	Slug       string
	Title      string
	PageType   string
	Status     string
	Locked     bool
	Preview    bool
	Markdown   string
	Paragraphs []WikiParagraph
	Backlinks  []string

	Editing    bool
	EditBody   string
	ActiveCite string
}

// WikiActions wires Wiki view events to the app controller.
type WikiActions struct {
	OnSelectPage   func(slug string)
	OnSelectType   func(pageType string)
	OnSelectCite   func(anchorID string)
	OnToggleEdit   func()
	OnSaveEdit     func()
	OnToggleLock   func()
	OnRebuildPage  func(slug string)
	OnAskAboutPage func(slug string)
}

var wikiTypeFilters = []struct {
	Key   string
	Label string
}{
	{"all", "全部"},
	{"topic", "主题"},
	{"concept", "概念"},
	{"person", "人物"},
	{"place", "地点"},
	{"event", "事件"},
	{"claim", "命题"},
}

// RenderWiki renders the seamless 2-column Wiki space matching ardea-workbench-b.html.
func RenderWiki(c v.C, tok Tokens, st *WikiViewState, act WikiActions) {
	if st.TypeFilter == "" {
		st.TypeFilter = "all"
	}
	filtered := filterWikiItems(st.Items, st.FilterQuery, st.TypeFilter)

	v.Row(c).Grow(1).FillHeight().Children(func() {
		// Left inner directory (256px, hairline right border, no heavy outer box).
		v.Column(c).Width(256).Shrink(0).Background(tok.Bg).Pad(12).Gap(8).FillHeight().Children(func() {
			v.TextField(c, &st.FilterQuery, "", "筛选 Wiki...")
			v.Flow(c).Gap(4).Children(func() {
				for _, tf := range wikiTypeFilters {
					item := tf
					active := st.TypeFilter == item.Key
					bg := tok.Bg
					fg := tok.TextMuted
					if active {
						bg = tok.Active
						fg = tok.Text
					}
					chipCtx := c.Key("wt:" + item.Key)
					chip := v.Row(chipCtx).Background(bg).Radius(5).PadX(7).PadY(3).Hit(v.ID(chipCtx), item.Label).Children(func() {
						t := v.Text(c, item.Label).FontSize(11).Color(fg)
						if active {
							t.Bold()
						}
					})
					if chip.Clicked() {
						st.TypeFilter = item.Key
						if act.OnSelectType != nil {
							act.OnSelectType(item.Key)
						}
					}
				}
			})
			v.Row(c).Height(1).FillWidth().Background(tok.BorderSub)

			v.Scroll(c).Grow(1).Children(func() {
				v.Column(c).Gap(2).FillWidth().Children(func() {
					if len(filtered) == 0 {
						v.Wrap(c, "暂无匹配条目。可在「体检」运行编译，或在「知识地图」按需编译。").FontSize(12).Color(tok.TextMuted).Pad(8)
						return
					}
					for i, it := range filtered {
						item := it
						selected := item.Slug == st.Slug
						bg := tok.Bg
						fg := tok.TextMuted
						if selected {
							bg = tok.Active
							fg = tok.Text
						}
						rowCtx := c.KeyInt(i)
						row := v.Row(rowCtx).Background(bg).Radius(6).PadX(8).PadY(7).Gap(6).FillWidth().Items(v.Center).Hit(v.ID(rowCtx), item.Slug).Children(func() {
							v.Icon(c, IconWiki).Size(13, 13).Color(tok.TextFaint)
							lbl := v.Text(c, TruncateLabel(orDefault(item.Title, item.Slug), 14)).FontSize(12.5).Color(fg).Grow(1)
							if selected {
								lbl.Bold()
							}
							v.Text(c, WikiTypeLabel(item.PageType)).FontSize(10.5).Color(tok.TextFaint)
						})
						if row.Clicked() && act.OnSelectPage != nil {
							act.OnSelectPage(item.Slug)
						}
					}
				})
			})
		})

		v.Row(c).Width(1).FillHeight().Background(tok.Border)

		// Right editorial reading pane.
		v.Scroll(c).Grow(1).FillHeight().Background(tok.Bg).Children(func() {
			v.Column(c).PadX(32).PadY(24).Gap(14).MaxWidth(780).Children(func() {
				if strings.TrimSpace(st.Slug) == "" {
					v.Text(c, "选择左侧任意 Wiki 条目开始阅读").FontSize(16).Bold().Color(tok.Text)
					v.Wrap(c, "Wiki 区分概念、主题、人物、地点、事件与命题；每个段落都标注原典引文，点击 [^n] 可在右侧伴读检视器核对原文与各书立场。").FontSize(13).Color(tok.TextMuted)
					return
				}

				tBg, tFg := WikiTypeBadgeColors(tok, st.PageType)
				lockLabel := "锁定"
				if st.Locked {
					lockLabel = "解锁"
				}
				editLabel := "编辑"
				if st.Editing {
					editLabel = "取消编辑"
				}

				v.Flow(c).Gap(6).Children(func() {
					Pill(c, WikiTypeLabel(st.PageType), tBg, tFg)
					if st.Locked {
						Pill(c, "人工节保护", tok.DirectBg, tok.DirectFg)
					}
					if st.Preview {
						Pill(c, "预览编译", tok.WarnBg, tok.WarnFg)
					}
					if st.Status == "needs_review" {
						Pill(c, "含待复核引文", tok.DangerBg, tok.DangerFg)
					}
					if v.Button(c, editLabel).Icon(IconEdit).Small().Outline().Clicked() && act.OnToggleEdit != nil {
						act.OnToggleEdit()
					}
					if v.Button(c, "重编").Icon(IconRefresh).Small().Outline().Clicked() && act.OnRebuildPage != nil {
						act.OnRebuildPage(st.Slug)
					}
					if v.Button(c, lockLabel).Small().Ghost().Clicked() && act.OnToggleLock != nil {
						act.OnToggleLock()
					}
					if v.Button(c, "围绕提问").Small().Secondary().Clicked() && act.OnAskAboutPage != nil {
						act.OnAskAboutPage(st.Slug)
					}
				})

				v.Text(c, orDefault(st.Title, st.Slug)).FontSize(22).Bold().Color(tok.Text)

				if st.Editing {
					v.TextArea(c, &st.EditBody, "", "编辑 Wiki Markdown...").Height(380)
					v.Row(c).Items(v.Center).Children(func() {
						v.Text(c, "保存后将自动保留人工编辑状态，并建议锁定页面防止重编覆盖。").FontSize(11.5).Color(tok.TextMuted).Grow(1)
						if v.Button(c, "保存修改").Icon(IconCheck).Clicked() && act.OnSaveEdit != nil {
							act.OnSaveEdit()
						}
					})
					return
				}

				if len(st.Paragraphs) > 0 {
					for pi, p := range st.Paragraphs {
						para := p
						paraBg := tok.DirectBg
						stripCol := tok.DirectFg
						tagLabel := "原文明示"
						if para.Kind == "contrast" {
							paraBg = tok.GapBg
							stripCol = tok.GapFg
							tagLabel = "立场分歧"
						} else if para.Kind == "neutral" && para.Heading != "" {
							paraBg = tok.SynthBg
							stripCol = tok.SynthFg
							tagLabel = "跨书归纳"
						}
						v.Row(c.KeyInt(pi)).Background(paraBg).Radius(6).Children(func() {
							v.Row(c).Width(3).FillHeight().Background(stripCol)
							v.Column(c).PadX(14).PadY(12).Gap(6).Grow(1).Children(func() {
								v.Row(c).Gap(8).Items(v.Center).Children(func() {
									v.Text(c, tagLabel).FontSize(11).Bold().Color(stripCol)
									if para.Heading != "" {
										v.Text(c, "· "+para.Heading).FontSize(12).Bold().Color(tok.Text)
									}
								})
								v.Wrap(c, para.Text).FontSize(13.5).Color(tok.Text)
								if len(para.Cites) > 0 {
									v.Flow(c).Gap(6).Children(func() {
										for ci, cid := range para.Cites {
											anchorID := cid
											active := st.ActiveCite == anchorID
											cBg, cFg, cBd := tok.CardAlt, tok.AccentText, tok.Border
											if active {
												cBg, cFg, cBd = tok.WarnBg, tok.WarnFg, tok.WarnFg
											}
											cCtx := c.Key("cite:" + anchorID + fmtInt(ci))
											chip := v.Row(cCtx).Background(cBg).Border(1, cBd).Radius(4).PadX(6).PadY(2).Hit(v.ID(cCtx), anchorID).Children(func() {
												v.Text(c, "[^"+TruncateLabel(anchorID, 12)+"]").FontSize(11).Mono().Bold().Color(cFg)
											})
											if chip.Clicked() {
												st.ActiveCite = anchorID
												if act.OnSelectCite != nil {
													act.OnSelectCite(anchorID)
												}
											}
										}
									})
								}
							})
						})
					}
				} else {
					v.Column(c).Background(tok.DirectBg).Radius(6).PadX(16).PadY(14).Children(func() {
						v.Wrap(c, orDefault(st.Markdown, "暂无正文内容。")).FontSize(13.5).Color(tok.Text)
					})
				}

				if len(st.Backlinks) > 0 {
					v.Column(c).Background(tok.CardAlt).Border(1, tok.Border).Radius(8).PadX(14).PadY(10).Gap(6).Children(func() {
						v.Text(c, "关联条目").FontSize(11.5).Bold().Color(tok.TextMuted)
						v.Flow(c).Gap(6).Children(func() {
							for bi, bl := range st.Backlinks {
								target := bl
								if v.Button(c.KeyInt(bi), "[[ "+TruncateLabel(target, 18)+" ]]").Small().Ghost().Clicked() && act.OnSelectPage != nil {
									act.OnSelectPage(target)
								}
							}
						})
					})
				}
			})
		})
	})
}

func filterWikiItems(items []WikiItem, q, typeFilter string) []WikiItem {
	q = strings.ToLower(strings.TrimSpace(q))
	var out []WikiItem
	for _, it := range items {
		if typeFilter != "" && typeFilter != "all" && !strings.EqualFold(it.PageType, typeFilter) {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(it.Title), q) && !strings.Contains(strings.ToLower(it.Slug), q) {
			continue
		}
		out = append(out, it)
	}
	return out
}

func fmtInt(i int) string {
	return string(rune('0' + i%10))
}

// Unused gfx import guard if needed.
var _ = gfx.Color{}
