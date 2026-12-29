package views

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/vivaui/viva/gfx"
	v "github.com/vivaui/viva/ui"
	"github.com/vivaui/viva/ui/hovercard"
)

// CitePreview holds metadata shown in a Wiki citation hover card.
type CitePreview struct {
	BookID       string
	BookTitle    string
	SectionTitle string
	Excerpt      string
	Status       string // "active" | "needs_review" | "orphaned"
}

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

// WikiTypeFilter is one page-type chip in the Wiki directory.
type WikiTypeFilter struct {
	Key   string
	Label string
}

// WikiHeading is one H2 heading used by the in-page TOC.
type WikiHeading struct {
	Title  string
	Offset int
}

// WikiViewState holds the state of the standalone 2-column Obsidian/Waitforit Wiki knowledge base.
type WikiViewState struct {
	AnchorLabels map[string]string
	CitePreviews map[string]CitePreview
	FilterQuery  string
	TypeFilter   string // "all" | "concept" | "topic" | "person" | "place" | "event" | "claim" | custom
	Items        []WikiItem

	Slug              string
	Title             string
	PageType          string
	Status            string
	Locked            bool
	Preview           bool
	Markdown          string
	AnchorMap         map[string]string
	Paragraphs        []WikiParagraph
	Backlinks         []string
	Incoming          []string // true incoming backlinks: pages linking to this page
	Outgoing          []string // outgoing wikilinks mentioned by this page
	CustomTypeFilters []WikiTypeFilter

	TOCJumpPending bool
	TOCJumpOffset  int
	LastTOCJumpY   float32

	Mode       string // "read" | "split" | "source"
	Editing    bool
	EditBody   string
	ActiveCite string

	ArticleMD MarkdownBlockState
	PreviewMD MarkdownBlockState

	pageMenuOpen      bool
	NewPageOpen       bool
	NewPageTitle      string
	NewPageType       string
	NewPageBody       string
	RenameOpen        bool
	RenameTitle       string
	DeleteConfirmOpen bool
}

// WikiActions wires Wiki view events to the app controller.
type WikiActions struct {
	OnSelectPage   func(slug string)
	OnSelectType   func(pageType string)
	OnSelectCite   func(anchorID string)
	OnOpenWikiLink func(slug string)
	OnChangeMode   func(mode string)
	OnToggleEdit   func()
	OnSaveEdit     func()
	OnToggleLock   func()
	OnRebuildPage  func(slug string)
	OnAskAboutPage func(slug string)
	OnPinCite      func(anchorID string)
	OnCreatePage   func(title, pageType, body string)
	OnRenamePage   func(slug, newTitle string)
	OnDeletePage   func(slug string)
	OnExportPage   func(slug string)
}

var wikiNewPageTypes = []string{"note", "concept", "topic", "person", "place", "event", "work", "claim"}

var wikiTypeFilters = []WikiTypeFilter{
	{"all", "全部"},
	{"topic", "主题"},
	{"concept", "概念"},
	{"person", "人物"},
	{"place", "地点"},
	{"event", "事件"},
	{"work", "著作"},
	{"claim", "命题"},
	{"source", "来源"},
}

var wikiEditorModes = []struct {
	Key   string
	Label string
}{
	{"read", "阅读"},
	{"split", "分栏"},
	{"source", "源码"},
}

var wikiToolbarSnippets = []struct {
	Label   string
	Snippet string
}{
	{"H2", "\n## 小节标题\n"},
	{"H3", "\n### 子标题\n"},
	{"粗体", " **重点** "},
	{"斜体", " *斜体* "},
	{"引用", "\n> 引文摘录\n"},
	{"空白", "\n> [!gap] 库中空白\n> 说明当前书库尚缺的一手文献。\n"},
	{"双链", " [[相关概念]] "},
	{"引文", " [^anc-id] "},
	{"代码", "\n```markdown\n示例内容\n```\n"},
}

// RenderWiki renders the seamless 2-column Obsidian/Waitforit Wiki space with live Markdown reading and split/source editing.
func RenderWiki(tok Tokens, st *WikiViewState, act WikiActions) {
	if st.TypeFilter == "" {
		st.TypeFilter = "all"
	}
	if st.Mode == "" {
		if st.Editing {
			st.Mode = "source"
		} else {
			st.Mode = "read"
		}
	} else {
		st.Editing = st.Mode != "read"
	}
	filtered := filterWikiItems(st.Items, st.FilterQuery, st.TypeFilter)
	typeFilters := make([]WikiTypeFilter, 0, len(wikiTypeFilters)+len(st.CustomTypeFilters))
	typeFilters = append(typeFilters, wikiTypeFilters...)
	typeFilters = append(typeFilters, st.CustomTypeFilters...)

	openWiki := act.OnOpenWikiLink
	if openWiki == nil {
		openWiki = act.OnSelectPage
	}

	v.Row().Grow(1).FillHeight().Children(func() {
		// Left inner directory (232px, subtle glass rail).
		v.Column().Width(232).Shrink(0).Background(tok.GlassSidebar).PadX(14).PadY(14).Gap(8).FillHeight().Children(func() {
			v.Row().Gap(6).Items(v.Center).Children(func() {
				v.TextField(&st.FilterQuery, "", "筛选 Wiki...").Grow(1)
				if IconButton(tok, IconPlus, "新建 Wiki 页面").Clicked() {
					st.NewPageOpen = true
					st.NewPageTitle = ""
					if strings.TrimSpace(st.NewPageType) == "" {
						st.NewPageType = "note"
					}
					st.NewPageBody = ""
				}
			})
			typeKeys := make([]string, 0, len(typeFilters))
			typeLabels := make(map[string]string, len(typeFilters))
			for _, tf := range typeFilters {
				typeKeys = append(typeKeys, tf.Key)
				lbl := tf.Label
				if tf.Key == "all" {
					lbl = "全部类型"
				}
				typeLabels[tf.Key] = lbl
			}
			nextType := st.TypeFilter
			if v.Select(&nextType, typeKeys, func(k string) string { return typeLabels[k] }).FillWidth().Changed() && nextType != st.TypeFilter {
				st.TypeFilter = nextType
				if act.OnSelectType != nil {
					act.OnSelectType(nextType)
				}
			}
			v.Row().Height(1).FillWidth().Background(tok.BorderSub)

			v.Scroll().Grow(1).Children(func() {
				v.Column().Gap(2).FillWidth().Children(func() {
					if len(filtered) == 0 {
						v.Wrap("暂无匹配条目。可在「体检」运行编译，或在「知识地图」按需编译。").FontSize(12).Color(tok.TextMuted).Pad(8)
						return
					}
					for i, it := range filtered {
						item := it
						selected := item.Slug == st.Slug
						bg := tok.Clear
						fg := tok.TextMuted
						if selected {
							bg = tok.AccentSoft
							fg = tok.Text
						}
						v.KeyInt(i)
						_, dotFg := WikiTypeBadgeColors(tok, item.PageType)
						row := Interactive(tok, v.Row().Background(bg).Radius(9).PadX(9).PadY(8).Gap(7).FillWidth().Items(v.Center).Hit(v.ID(), item.Slug)).Focus(v.Look{}.Ring(2, tok.Accent.WithAlpha(0.45)))
						if !selected {
							row = row.Hover(v.Look{}.Background(tok.Hover))
						}
						row.Children(func() {
							StatusDot(dotFg)
							lbl := v.Text(TruncateLabel(orDefault(item.Title, item.Slug), 14)).FontSize(12.5).Color(fg).Grow(1)
							if selected {
								lbl.Weight(gfx.WeightSemibold)
							}
							v.Text(WikiTypeLabel(item.PageType)).FontSize(10.5).Color(tok.TextFaint)
						})
						if row.Clicked() && act.OnSelectPage != nil {
							act.OnSelectPage(item.Slug)
						}
					}
				})
			})
		})

		v.Row().Width(1).FillHeight().Background(tok.BorderSub)

		if st.Mode == "read" {
			renderWikiReading(tok, st, act, openWiki)
		} else {
			// Right Waitforit/Obsidian reading & editing stage.
			v.Scroll().Grow(1).FillHeight().Children(func() {
				paneMaxW := float32(760)
				if st.Mode == "split" {
					paneMaxW = 1160
				}
				v.Column().FillWidth().Items(v.Center).Children(func() {
					v.Column().PadX(36).PadY(26).Gap(16).MaxWidth(paneMaxW).FillWidth().Children(func() {
						if strings.TrimSpace(st.Slug) == "" {
							EmptyState(tok, IconWiki, "选择左侧任意 Wiki 条目开始阅读",
								"Wiki 区分概念、主题、人物、地点、事件与命题；每个段落都标注原典引文，点击引文编号可在右侧伴读检视器核对原文与各书立场。", nil)
							return
						}

						tBg, tFg := WikiTypeBadgeColors(tok, st.PageType)

						// Editorial note header + badges + mode switcher.
						v.Wrap(orDefault(st.Title, st.Slug)).FontSize(26).Bold().Color(tok.Text)

						v.Flow().Gap(6).Children(func() {
							Pill(WikiTypeLabel(st.PageType), tBg, tFg)
							if st.Locked {
								Pill("含手动编辑", tok.DirectBg, tok.DirectFg)
							}
							if st.Preview {
								Pill("快速概览", tok.WarnBg, tok.WarnFg)
							}
							if st.Status == "needs_review" {
								Pill("含待复核引文", tok.DangerBg, tok.DangerFg)
							}
						})

						v.Flow().Gap(8).Children(func() {
							renderWikiModeToggle(tok, st, act)
							if v.Button("围绕提问").Small().Secondary().Clicked() && act.OnAskAboutPage != nil {
								act.OnAskAboutPage(st.Slug)
							}
							renderWikiPageMenuButton(st, act, "wiki-edit-more")
						})
						v.Row().Height(1).FillWidth().Background(tok.BorderSub)

						if st.Mode == "source" || st.Mode == "split" {
							if st.EditBody == "" {
								st.EditBody = wikiArticleMarkdown(st)
							}
							// Formatting toolbar + Split preview toggle + Save (Cmd/Ctrl+S).
							v.Row().Background(tok.Surface).Border(1, tok.BorderSub).Radius(8).PadX(10).PadY(6).Gap(8).Items(v.Center).Children(func() {
								v.Flow().Gap(4).Grow(1).Children(func() {
									for ti, tb := range wikiToolbarSnippets {
										btnItem := tb
										v.Key("mdtb:" + strconv.Itoa(ti))
										if v.Button(btnItem.Label).XSmall().Ghost().Clicked() {
											st.EditBody = appendMarkdownSnippet(st.EditBody, btnItem.Snippet)
										}
									}
								})
								splitBtn := v.Button("分栏预览").XSmall().Shrink(0)
								if st.Mode == "split" {
									splitBtn = splitBtn.Secondary()
								} else {
									splitBtn = splitBtn.Outline()
								}
								if splitBtn.Clicked() {
									next := "split"
									if st.Mode == "split" {
										next = "source"
									}
									st.Mode = next
									st.Editing = true
									if act.OnChangeMode != nil {
										act.OnChangeMode(next)
									}
								}
								if v.Button("保存修改").Icon(IconCheck).Small().Shrink(0).Clicked() && act.OnSaveEdit != nil {
									act.OnSaveEdit()
								}
							})
							if v.Shortcut(v.Primary, "s") && act.OnSaveEdit != nil {
								act.OnSaveEdit()
							}

							if st.Mode == "split" {
								v.Row().Gap(16).FillWidth().Items(v.Start).Children(func() {
									v.Column().Grow(1).Width(0).Gap(6).Children(func() {
										v.Text("Markdown 源码").FontSize(11.5).Bold().Color(tok.TextMuted)
										v.TextArea(&st.EditBody, "Wiki 源码", "输入 Markdown...").Mono().MonoFace(tok.MonoFace).Height(500).FillWidth()
									})
									v.Column().Grow(1).Width(0).Background(tok.Surface).Border(1, tok.BorderSub).Radius(8).Pad(20).Gap(8).Children(func() {
										v.Text("实时预览").FontSize(11.5).Bold().Color(tok.TextMuted)
										v.Row().Height(1).FillWidth().Background(tok.BorderSub)
										RenderMarkdownBlock(tok, &st.PreviewMD, "Wiki 实时预览", orDefault(st.EditBody, "（空文档）"), MarkdownBlockOpts{
											AnchorMap: st.AnchorMap,
											OnClickCite: func(id string) {
												st.ActiveCite = id
												if act.OnSelectCite != nil {
													act.OnSelectCite(id)
												}
											},
											OnClickWiki: openWiki,
										})
									})
								})
							} else {
								v.TextArea(&st.EditBody, "Wiki 源码", "输入 Markdown...").Mono().MonoFace(tok.MonoFace).Height(520).FillWidth()
							}
							return
						}

						// Reading mode: continuous Waitforit editorial prose rendered via Viva MarkdownView.
						articleMD := wikiArticleMarkdown(st)
						RenderMarkdownBlock(tok, &st.ArticleMD, "Wiki 正文", orDefault(articleMD, "暂无正文内容。"), MarkdownBlockOpts{
							AnchorMap: st.AnchorMap,
							OnClickCite: func(id string) {
								st.ActiveCite = id
								if act.OnSelectCite != nil {
									act.OnSelectCite(id)
								}
							},
							OnClickWiki: openWiki,
						})

						// Provenance quick strip if citations exist.
						cites := st.ArticleMD.Cites
						if len(cites) == 0 {
							for _, p := range st.Paragraphs {
								cites = append(cites, p.Cites...)
							}
						}
						if len(cites) > 0 {
							renderWikiCitationStrip(tok, st, cites, act)
						}

						if len(st.Backlinks) > 0 {
							v.Column().Background(tok.CardAlt).Border(1, tok.Border).Radius(8).PadX(14).PadY(10).Gap(6).Children(func() {
								v.Text("双向关联条目").FontSize(11.5).Bold().Color(tok.TextMuted)
								v.Flow().Gap(6).Children(func() {
									for bi, bl := range st.Backlinks {
										target := bl
										v.KeyInt(bi)
										if v.Button("[[ "+TruncateLabel(target, 20)+" ]]").Small().Ghost().Clicked() && openWiki != nil {
											openWiki(target)
										}
									}
								})
							})
						}
					})
				})
			})
		}
	})
	renderWikiModals(tok, st, act)
}

func renderWikiReading(tok Tokens, st *WikiViewState, act WikiActions, openWiki func(string)) {
	if strings.TrimSpace(st.Slug) == "" {
		v.Scroll().Grow(1).FillHeight().Children(func() {
			v.Column().FillWidth().Items(v.Center).Children(func() {
				v.Column().PadX(36).PadY(26).Gap(16).MaxWidth(760).FillWidth().Children(func() {
					EmptyState(tok, IconWiki, "选择左侧任意 Wiki 条目开始阅读",
						"Wiki 区分概念、主题、人物、地点、事件与命题；每个段落都标注原典引文，点击引文编号可在右侧伴读检视器核对原文与各书立场。", nil)
				})
			})
		})
		return
	}
	articleMD := wikiArticleMarkdown(st)
	renderedSource, _ := PreprocessArdeaMarkdownWithMap(articleMD, st.AnchorMap)
	headings := extractWikiHeadings(renderedSource)
	paneMaxW := float32(760)

	paneMaxW += 60
	v.Column().Grow(1).FillHeight().PadX(28).PadY(22).Items(v.Center).Children(func() {
		paper := v.Column().PadX(48).PadY(38).Gap(16).MaxWidth(paneMaxW).FillWidth().Grow(1).FillHeight()
		paper = PaperSurface(tok, paper, tok.RadiusCard)
		paper.Children(func() {
			tBg, tFg := WikiTypeBadgeColors(tok, st.PageType)
			SerifText(tok, orDefault(st.Title, st.Slug), 26, 35, gfx.WeightBold, tok.Text, 3)
			v.Row().Gap(6).Items(v.Center).Children(func() {
				Pill(WikiTypeLabel(st.PageType), tBg, tFg)
				if st.Locked {
					Pill("含手动编辑", tok.DirectBg, tok.DirectFg)
				}
				if st.Preview {
					Pill("快速概览", tok.WarnBg, tok.WarnFg)
				}
				if st.Status == "needs_review" {
					Pill("含待复核引文", tok.DangerBg, tok.DangerFg)
				}
				v.Spacer()
				if v.Button("围绕提问").XSmall().Ghost().Clicked() && act.OnAskAboutPage != nil {
					act.OnAskAboutPage(st.Slug)
				}
				renderWikiPageMenuButton(st, act, "wiki-read-more")
			})
			if len(headings) >= 3 {
				v.Column().Background(tok.CardAlt).Border(1, tok.BorderSub).Radius(12).PadX(12).PadY(9).Gap(6).Children(func() {
					v.Row().Gap(6).Items(v.Center).Children(func() {
						v.Text("目录").FontSize(11).Bold().Color(tok.TextMuted).Grow(1)
						v.Text(fmt.Sprintf("%d 个小节", len(headings))).FontSize(10.5).Color(tok.TextFaint)
					})
					v.Flow().Gap(5).Children(func() {
						for hi, h := range headings {
							hh := h
							v.Key("wiki-toc:" + strconv.Itoa(hi))
							btn := v.Button(TruncateLabel(hh.Title, 20)).XSmall().Ghost().Hit(v.ID(), "目录 · "+hh.Title)
							if btn.Clicked() {
								st.TOCJumpPending = true
								st.TOCJumpOffset = hh.Offset
							}
						}
					})
				})
			}
			v.Row().Height(1).FillWidth().Background(tok.BorderSub)

			articleScroll := v.Scroll().Grow(1).FillWidth().Children(func() {
				v.Column().PadX(0).PadY(4).Gap(16).FillWidth().Children(func() {
					RenderMarkdownBlock(tok, &st.ArticleMD, "Wiki 正文", orDefault(articleMD, "暂无正文内容。"), MarkdownBlockOpts{
						AnchorMap: st.AnchorMap,
						OnClickCite: func(id string) {
							st.ActiveCite = id
							if act.OnSelectCite != nil {
								act.OnSelectCite(id)
							}
						},
						OnClickWiki: openWiki,
					})

					cites := st.ArticleMD.Cites
					if len(cites) == 0 {
						for _, p := range st.Paragraphs {
							cites = append(cites, p.Cites...)
						}
					}
					if len(cites) > 0 {
						renderWikiCitationStrip(tok, st, cites, act)
					}

					renderWikiBacklinkSections(tok, st, openWiki)
				})
			})
			if st.TOCJumpPending {
				if y, ok := st.ArticleMD.SourceOffsetY(st.TOCJumpOffset); ok {
					if y < 0 {
						y = 0
					}
					articleScroll.ScrollState().ScrollTo(y)
					st.LastTOCJumpY = y
				}
				st.TOCJumpPending = false
			}
		})
	})
}

func renderWikiCitationStrip(tok Tokens, st *WikiViewState, cites []string, act WikiActions) {
	v.Row().Height(1).FillWidth().Background(tok.BorderSub)
	v.Row().Gap(8).Items(v.Center).Children(func() {
		v.Text("原典引文").FontSize(11.5).Bold().Color(tok.TextMuted)
		v.Flow().Gap(6).Grow(1).Items(v.Center).Children(func() {
			seen := map[string]bool{}
			for ci, cid := range cites {
				if cid == "" || seen[cid] {
					continue
				}
				seen[cid] = true
				anchorID := cid
				active := st.ActiveCite == anchorID
				v.Key("wikicite:" + anchorID + strconv.Itoa(ci))
				v.Row().Gap(2).Items(v.Center).Children(func() {
					lbl := fmt.Sprintf("[引文 %d]", ci+1)
					if st.AnchorLabels != nil {
						if custom := strings.TrimSpace(st.AnchorLabels[anchorID]); custom != "" {
							lbl = custom
						}
					}
					chipKey := "cite:" + anchorID + strconv.Itoa(ci)
					chipBox, clicked := CiteChipBox(tok, chipKey, anchorID, lbl, active, anchorID)
					if clicked {
						st.ActiveCite = anchorID
						if act.OnSelectCite != nil {
							act.OnSelectCite(anchorID)
						}
					}
					if prev, ok := st.CitePreviews[anchorID]; ok {
						cs := BookCoverStyleFor(prev.BookID)
						dotCol := tok.Green
						switch prev.Status {
						case "needs_review":
							dotCol = tok.Amber
						case "orphaned", "missing":
							dotCol = tok.Red
						}
						hc := &hovercard.Card{
							Anchor: chipBox,
							Body: func() {
								v.Row().Gap(12).Items(v.Start).FillWidth().Children(func() {
									v.Row().Size(36, 52).Radius(4).Shrink(0).Draw(func(dc *v.DrawContext) {
										if dc == nil {
											return
										}
										drawMiniHardcover(tok, dc.Canvas, dc.Rect, cs)
									})
									v.Column().Gap(4).Grow(1).Shrink(1).Width(0).Children(func() {
										v.Row().Gap(5).Items(v.Center).Children(func() {
											StatusDot(dotCol)
											v.Text(TruncateLabel(orDefault(prev.BookTitle, "原典"), 18)).FontSize(11.5).Weight(gfx.WeightSemibold).Color(tok.Text).Ellipsis()
										})
										if strings.TrimSpace(prev.SectionTitle) != "" {
											v.Text(TruncateLabel(prev.SectionTitle, 24)).FontSize(10.5).Color(tok.TextFaint).Ellipsis()
										}
										v.Wrap("“" + TruncateLabel(orDefault(prev.Excerpt, "点击前往精读查看原典上下文"), 68) + "”").FontSize(11.5).Color(tok.TextMuted)
									})
								})
							},
						}
						hc.Width(316).Delays(220*time.Millisecond, 150*time.Millisecond)
						hovercard.View("hc:"+chipKey, hc)
					}
					pinBtn := v.Button("＋证据板").XSmall().Ghost().Tooltip("钉入证据板").Hit(v.ID(), "钉入证据板")
					if pinBtn.Clicked() && act.OnPinCite != nil {
						act.OnPinCite(anchorID)
					}
				})
			}
		})
	})
}

func renderWikiBacklinkSections(tok Tokens, st *WikiViewState, openWiki func(string)) {
	if len(st.Incoming) > 0 {
		v.Column().Background(tok.CardAlt).Border(1, tok.Border).Radius(8).PadX(14).PadY(10).Gap(6).Children(func() {
			v.Text("入链 · 引用本页").FontSize(11.5).Bold().Color(tok.TextMuted)
			v.Flow().Gap(6).Children(func() {
				for bi, bl := range st.Incoming {
					target := bl
					v.Key("inlink:" + strconv.Itoa(bi))
					if v.Button("[[ "+TruncateLabel(target, 20)+" ]]").Small().Ghost().Clicked() && openWiki != nil {
						openWiki(target)
					}
				}
			})
		})
	}
	if len(st.Outgoing) > 0 {
		v.Column().Background(tok.CardAlt).Border(1, tok.Border).Radius(8).PadX(14).PadY(10).Gap(6).Children(func() {
			v.Text("出链 · 本页提及").FontSize(11.5).Bold().Color(tok.TextMuted)
			v.Flow().Gap(6).Children(func() {
				for bi, bl := range st.Outgoing {
					target := bl
					v.Key("outlink:" + strconv.Itoa(bi))
					if v.Button("[[ "+TruncateLabel(target, 20)+" ]]").Small().Ghost().Clicked() && openWiki != nil {
						openWiki(target)
					}
				}
			})
		})
	}
}

func extractWikiHeadings(src string) []WikiHeading {
	var out []WikiHeading
	offset := 0
	for _, line := range strings.SplitAfter(src, "\n") {
		trimmed := strings.TrimSpace(strings.TrimSuffix(line, "\n"))
		if strings.HasPrefix(trimmed, "## ") {
			title := strings.TrimSpace(strings.TrimPrefix(trimmed, "## "))
			if title != "" {
				out = append(out, WikiHeading{Title: title, Offset: offset + strings.Index(line, "## ")})
			}
		}
		offset += len(line)
	}
	return out
}

func wikiArticleMarkdown(st *WikiViewState) string {
	if strings.TrimSpace(st.Markdown) != "" {
		return st.Markdown
	}
	if len(st.Paragraphs) == 0 {
		return ""
	}
	var b strings.Builder
	for i, p := range st.Paragraphs {
		if i > 0 {
			b.WriteString("\n\n")
		}
		switch p.Kind {
		case "contrast":
			title := p.Heading
			if title == "" {
				title = "立场分歧"
			}
			b.WriteString("> [!contrast] ")
			b.WriteString(title)
			b.WriteString("\n> ")
			b.WriteString(strings.ReplaceAll(strings.TrimSpace(p.Text), "\n", "\n> "))
		default:
			if p.Heading != "" {
				b.WriteString("## ")
				b.WriteString(p.Heading)
				b.WriteString("\n\n")
			}
			b.WriteString(strings.TrimSpace(p.Text))
		}
		for _, c := range p.Cites {
			if c != "" && !strings.Contains(p.Text, "[^"+c+"]") {
				b.WriteString(" [^" + c + "]")
			}
		}
	}
	return b.String()
}

func appendMarkdownSnippet(body, snippet string) string {
	if body == "" {
		return strings.TrimLeft(snippet, "\n")
	}
	if strings.HasPrefix(snippet, "\n") && !strings.HasSuffix(body, "\n") {
		return body + snippet
	}
	return body + snippet
}

func renderWikiModeToggle(tok Tokens, st *WikiViewState, act WikiActions) {
	v.Row().Background(tok.CardAlt).Border(1, tok.Border).Radius(7).Pad(2).Gap(2).Shrink(0).Children(func() {
		isRead := st.Mode == "" || st.Mode == "read"
		if segBtn(tok, "阅读", isRead) && !isRead {
			st.Mode = "read"
			st.Editing = false
			if act.OnChangeMode != nil {
				act.OnChangeMode("read")
			}
		}
		if segBtn(tok, "编辑", !isRead) && isRead {
			st.Mode = "source"
			st.Editing = true
			if strings.TrimSpace(st.EditBody) == "" {
				st.EditBody = wikiArticleMarkdown(st)
			}
			if act.OnChangeMode != nil {
				act.OnChangeMode("source")
			}
		}
	})
}

func renderWikiPageMenuButton(st *WikiViewState, act WikiActions, key string) {
	v.Key(key)
	moreBtn := v.Button("").Icon(IconMore).IconOnly().Small().Ghost().Tooltip("页面操作")
	if moreBtn.Clicked() {
		st.pageMenuOpen = !st.pageMenuOpen
	}
	v.Menu(moreBtn, &st.pageMenuOpen, func(menu *v.MenuItems) {
		if menu.Item("由 AI 重新整理").Icon(IconRefresh).Clicked() && act.OnRebuildPage != nil {
			act.OnRebuildPage(st.Slug)
		}
		lockLbl := "锁定防覆盖"
		if st.Locked {
			lockLbl = "解除锁定"
		}
		if menu.Item(lockLbl).Icon(IconPin).Clicked() && act.OnToggleLock != nil {
			act.OnToggleLock()
		}
		menu.Separator()
		if menu.Item("重命名页面").Icon(IconEdit).Clicked() {
			st.RenameTitle = orDefault(st.Title, st.Slug)
			st.RenameOpen = true
		}
		if menu.Item("导出 Markdown").Icon(IconDownload).Clicked() && act.OnExportPage != nil {
			act.OnExportPage(st.Slug)
		}
		menu.Separator()
		isSystem := st.Slug == "index" || st.Slug == "log"
		if menu.Item("删除页面").Icon(IconTrash).Destructive().Disabled(isSystem).Clicked() {
			st.DeleteConfirmOpen = true
		}
	})
}

func renderWikiModals(tok Tokens, st *WikiViewState, act WikiActions) {
	if st.NewPageOpen {
		if strings.TrimSpace(st.NewPageType) == "" {
			st.NewPageType = "note"
		}
		submitCreate := func() {
			title := strings.TrimSpace(st.NewPageTitle)
			if title == "" {
				return
			}
			pt := st.NewPageType
			body := st.NewPageBody
			st.NewPageOpen = false
			st.NewPageTitle = ""
			st.NewPageBody = ""
			if act.OnCreatePage != nil {
				act.OnCreatePage(title, pt, body)
			}
		}
		v.Modal(&st.NewPageOpen, "新建 Wiki 页面", v.ModalSpec{Width: 460}, func() {
			v.Column().FillWidth().Gap(8).Children(func() {
				v.Row().Gap(8).Items(v.Center).Children(func() {
					v.Text("标题").FontSize(11.5).Color(tok.TextMuted)
					field := v.TextField(&st.NewPageTitle, "Wiki 页面标题", "例如：正义与德性").Grow(1)
					if field.Submitted() {
						submitCreate()
					}
				})
				v.Row().Gap(8).Items(v.Center).Children(func() {
					v.Text("类型").FontSize(11.5).Color(tok.TextMuted)
					v.Select(&st.NewPageType, wikiNewPageTypes, WikiTypeLabel).Width(180)
				})
				v.Text("初始正文（可选）").FontSize(11.5).Color(tok.TextMuted)
				v.TextArea(&st.NewPageBody, "初始正文", "可留空，创建后在编辑器中继续完善...").Height(110).FillWidth()
			})
		}, func() {
			if v.Button("取消").Small().Ghost().Clicked() {
				st.NewPageOpen = false
			}
			if v.Button("创建").Icon(IconCheck).Small().Disabled(strings.TrimSpace(st.NewPageTitle) == "").Clicked() {
				submitCreate()
			}
		})
	}
	if st.RenameOpen {
		submitRename := func() {
			title := strings.TrimSpace(st.RenameTitle)
			if title == "" {
				return
			}
			slug := st.Slug
			st.RenameOpen = false
			if act.OnRenamePage != nil {
				act.OnRenamePage(slug, title)
			}
		}
		v.Modal(&st.RenameOpen, "重命名 Wiki 页面", v.ModalSpec{Width: 420}, func() {
			v.Column().FillWidth().Gap(8).Children(func() {
				v.Text("输入新的页面标题（不会断开其他 Wiki 对本页的引用）").FontSize(12).Color(tok.TextMuted)
				field := v.TextField(&st.RenameTitle, "页面标题", "输入标题...").FillWidth()
				if field.Submitted() {
					submitRename()
				}
			})
		}, func() {
			if v.Button("取消").Small().Ghost().Clicked() {
				st.RenameOpen = false
			}
			if v.Button("保存").Icon(IconCheck).Small().Disabled(strings.TrimSpace(st.RenameTitle) == "").Clicked() {
				submitRename()
			}
		})
	}
	if st.DeleteConfirmOpen {
		v.Modal(&st.DeleteConfirmOpen, "删除 Wiki 页面", v.ModalSpec{Width: 420}, func() {
			v.Column().FillWidth().Gap(8).Children(func() {
				v.Wrap("确认删除页面「" + TruncateLabel(orDefault(st.Title, st.Slug), 36) + "」？").FontSize(13.5).Bold().Color(tok.Text)
				v.Wrap("此操作将移除对应的 Markdown 文件及其双向链接索引，且不可撤销。").FontSize(12).Color(tok.TextMuted)
			})
		}, func() {
			if v.Button("取消").Small().Ghost().Clicked() {
				st.DeleteConfirmOpen = false
			}
			if v.Button("确认删除").Small().Danger().Clicked() {
				slug := st.Slug
				st.DeleteConfirmOpen = false
				if act.OnDeletePage != nil {
					act.OnDeletePage(slug)
				}
			}
		})
	}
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
