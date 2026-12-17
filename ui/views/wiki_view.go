package views

import (
	"fmt"
	"strings"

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
	{"concept", "概念"},
	{"topic", "主题"},
	{"person", "人物"},
	{"event", "事件"},
	{"claim", "命题"},
}

// RenderWiki renders the 2-column Wiki space (inner multi-type directory + editorial page).
func RenderWiki(c v.C, tok Tokens, st *WikiViewState, act WikiActions) {
	if st.TypeFilter == "" {
		st.TypeFilter = "all"
	}
	filtered := filterWikiItems(st.Items, st.FilterQuery, st.TypeFilter)

	v.Row(c).Gap(12).Pad(14).Grow(1).Children(func() {
		v.Column(c).Width(252).Background(tok.Surface).Border(1, tok.BorderSub).Radius(tok.Radius).Pad(12).Gap(8).FillHeight().Children(func() {
			v.Row(c).Items(v.Center).Children(func() {
				v.Text(c, "Wiki 知识库").FontSize(14).Bold().Color(tok.Text)
				v.Spacer(c)
				Pill(c, fmt.Sprintf("%d 篇", len(st.Items)), tok.CardAlt, tok.TextMuted)
			})
			v.TextField(c, &st.FilterQuery, "", "搜索概念 / 人物 / 主题...")
			v.Flow(c).Gap(4).Children(func() {
				for _, tf := range wikiTypeFilters {
					item := tf
					if modeBtn(c, item.Label, st.TypeFilter == item.Key) {
						st.TypeFilter = item.Key
						if act.OnSelectType != nil {
							act.OnSelectType(item.Key)
						}
					}
				}
			})
			v.Scroll(c).Grow(1).Children(func() {
				v.Column(c).Gap(6).Children(func() {
					if len(filtered) == 0 {
						v.Column(c).Background(tok.CardAlt).Radius(6).Pad(12).Children(func() {
							v.Wrap(c, "暂无匹配条目。可在「体检」运行编译，或在「知识地图」按需编译。").FontSize(12).Color(tok.TextMuted)
						})
						return
					}
					for i, it := range filtered {
						item := it
						selected := item.Slug == st.Slug
						bg, bd := tok.Card, tok.BorderSub
						if selected {
							bg, bd = tok.AccentSoft, tok.Accent
						}
						tBg, tFg := WikiTypeBadgeColors(tok, item.PageType)
						statusDot := ""
						if item.Status == "needs_review" {
							statusDot = " · ⚠"
						} else if item.Locked {
							statusDot = " · 锁"
						}
						rowCtx := c.KeyInt(i)
						row := v.Column(rowCtx).Background(bg).Border(1, bd).Radius(6).PadX(10).PadY(8).Gap(4).Hit(v.ID(rowCtx), item.Slug).Children(func() {
							v.Row(c).Items(v.Center).Children(func() {
								Pill(c, WikiTypeLabel(item.PageType), tBg, tFg)
								v.Spacer(c)
								v.Text(c, fmt.Sprintf("%d 引%s", item.CiteCount, statusDot)).FontSize(10).Color(tok.TextFaint)
							})
							v.Text(c, TruncateLabel(orDefault(item.Title, item.Slug), 24)).FontSize(13).Bold().Color(tok.Text)
						})
						if row.Clicked() && act.OnSelectPage != nil {
							act.OnSelectPage(item.Slug)
						}
					}
				})
			})
		})

		v.Column(c).Background(tok.Surface).Border(1, tok.BorderSub).Radius(tok.Radius).PadX(18).PadY(16).Gap(10).Grow(1).FillHeight().Children(func() {
			if strings.TrimSpace(st.Slug) == "" {
				v.Text(c, "选择左侧任意 Wiki 条目开始阅读").FontSize(15).Bold().Color(tok.Text)
				v.Wrap(c, "Wiki 区分概念、主题、人物、地点、事件与命题；每个段落都标注原典引文，点击 [^n] 可在右侧伴读检视器核对原文与各书立场。").FontSize(12).Color(tok.TextMuted)
				return
			}

			tBg, tFg := WikiTypeBadgeColors(tok, st.PageType)
			v.Row(c).Gap(6).Items(v.Center).Children(func() {
				Pill(c, WikiTypeLabel(st.PageType), tBg, tFg)
				if st.Preview {
					Pill(c, "预览编译", tok.AmberSoft, tok.Amber)
				}
				if st.Status == "needs_review" {
					Pill(c, "含待复核引文", tok.RedSoft, tok.Red)
				}
				if st.Locked {
					Pill(c, "已人工锁定", tok.GreenSoft, tok.Green)
				}
			})

			lockLabel := "锁定"
			if st.Locked {
				lockLabel = "解锁"
			}
			editLabel := "编辑"
			if st.Editing {
				editLabel = "取消编辑"
			}

			v.Row(c).Gap(10).Items(v.Center).Children(func() {
				v.Text(c, TruncateLabel(orDefault(st.Title, st.Slug), 36)).FontSize(20).Bold().Color(tok.Text).Grow(1)
				v.Row(c).Gap(6).Items(v.Center).Children(func() {
					if v.Button(c, editLabel).Small().Ghost().Clicked() && act.OnToggleEdit != nil {
						act.OnToggleEdit()
					}
					if v.Button(c, lockLabel).Small().Ghost().Clicked() && act.OnToggleLock != nil {
						act.OnToggleLock()
					}
					if v.Button(c, "重编此页").Small().Secondary().Clicked() && act.OnRebuildPage != nil {
						act.OnRebuildPage(st.Slug)
					}
					if v.Button(c, "围绕提问").Small().Clicked() && act.OnAskAboutPage != nil {
						act.OnAskAboutPage(st.Slug)
					}
				})
			})

			v.Divider(c)

			if st.Editing {
				v.TextArea(c, &st.EditBody, "", "编辑 Wiki Markdown...").Grow(1)
				v.Row(c).Items(v.Center).Children(func() {
					v.Text(c, "保存后将自动保留人工编辑状态，并建议锁定页面防止重编覆盖。").FontSize(11).Color(tok.TextMuted).Grow(1)
					if v.Button(c, "保存修改").Clicked() && act.OnSaveEdit != nil {
						act.OnSaveEdit()
					}
				})
				return
			}

			v.Scroll(c).Grow(1).Children(func() {
				v.Column(c).Gap(10).Children(func() {
					if len(st.Paragraphs) > 0 {
						for pi, p := range st.Paragraphs {
							para := p
							paraBg, paraBorder := tok.Card, tok.BorderSub
							if para.Kind == "consensus" {
								paraBg, paraBorder = tok.GreenSoft, tok.Green
							} else if para.Kind == "contrast" {
								paraBg, paraBorder = tok.AmberSoft, tok.Amber
							}
							v.Column(c.KeyInt(pi)).Background(paraBg).Border(1, paraBorder).Radius(tok.Radius).PadX(14).PadY(12).Gap(6).Children(func() {
								if para.Heading != "" || para.Kind != "neutral" {
									v.Row(c).Gap(8).Items(v.Center).Children(func() {
										if para.Heading != "" {
											v.Text(c, para.Heading).FontSize(14).Bold().Color(tok.Text)
										}
										if para.Kind == "consensus" {
											Pill(c, "跨书共识", tok.Card, tok.Green)
										} else if para.Kind == "contrast" {
											Pill(c, "立场分歧", tok.Card, tok.Amber)
										}
									})
								}
								v.Wrap(c, para.Text).FontSize(13).Color(tok.Text)
								if len(para.Cites) > 0 {
									v.Flow(c).Gap(6).Children(func() {
										for ci, cid := range para.Cites {
											anchorID := cid
											btn := v.Button(c.KeyInt(ci), "[^"+TruncateLabel(anchorID, 14)+"]").Small()
											if st.ActiveCite != anchorID {
												btn = btn.Secondary()
											}
											if btn.Clicked() {
												st.ActiveCite = anchorID
												if act.OnSelectCite != nil {
													act.OnSelectCite(anchorID)
												}
											}
										}
									})
								}
							})
						}
					} else {
						v.Column(c).Background(tok.Card).Border(1, tok.BorderSub).Radius(tok.Radius).PadX(16).PadY(14).Children(func() {
							v.Wrap(c, orDefault(st.Markdown, "暂无正文内容。")).FontSize(13).Color(tok.Text)
						})
					}

					if len(st.Backlinks) > 0 {
						v.Column(c).Background(tok.CardAlt).Border(1, tok.BorderSub).Radius(tok.Radius).PadX(12).PadY(10).Gap(6).Children(func() {
							v.Text(c, "关联条目").FontSize(12).Bold().Color(tok.TextMuted)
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
