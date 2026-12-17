package views

import (
	"fmt"
	"strings"

	"github.com/vivaui/viva/gfx"
	v "github.com/vivaui/viva/ui"
)

// OutputsViewState holds state for the Outputs Studio (MD / PPT / Outline).
type OutputsViewState struct {
	FilterKind string // "all" | "md" | "ppt" | "outline"
	Items      []OutputDoc
	SelectedID string
	SlideIndex int
	EditingMD  bool
	EditBody   string
	ActiveCite string
}

// OutputsActions wires Outputs Studio interactions to the app controller.
type OutputsActions struct {
	OnSelectDoc  func(id string)
	OnSelectCite func(anchorID string)
	OnSaveMD     func(id, markdown string)
	OnExportDoc  func(doc OutputDoc)
	OnDeleteDoc  func(id string)
}

var outputKindFilters = []struct {
	Key   string
	Label string
}{
	{"all", "全部"},
	{"md", "Markdown"},
	{"ppt", "PPT 幻灯片"},
	{"outline", "对比大纲"},
}

// RenderOutputs renders the 2-column Outputs Studio.
func RenderOutputs(c v.C, tok Tokens, st *OutputsViewState, act OutputsActions) {
	if st.FilterKind == "" {
		st.FilterKind = "all"
	}

	var selected *OutputDoc
	for i := range st.Items {
		if st.Items[i].ID == st.SelectedID {
			selected = &st.Items[i]
			break
		}
	}

	v.Row(c).Gap(12).Pad(14).Grow(1).Children(func() {
		v.Column(c).Width(262).Background(tok.Surface).Border(1, tok.BorderSub).Radius(tok.Radius).Pad(12).Gap(8).FillHeight().Children(func() {
			v.Row(c).Items(v.Center).Children(func() {
				v.Text(c, "产出工作台").FontSize(14).Bold().Color(tok.Text)
				v.Spacer(c)
				Pill(c, fmt.Sprintf("%d 份", len(st.Items)), tok.CardAlt, tok.TextMuted)
			})
			v.Flow(c).Gap(4).Children(func() {
				for _, kf := range outputKindFilters {
					item := kf
					if modeBtn(c, item.Label, st.FilterKind == item.Key) {
						st.FilterKind = item.Key
					}
				}
			})
			v.Scroll(c).Grow(1).Children(func() {
				v.Column(c).Gap(6).Children(func() {
					count := 0
					for i := range st.Items {
						doc := st.Items[i]
						if st.FilterKind != "all" && doc.Kind != st.FilterKind {
							continue
						}
						count++
						isSel := doc.ID == st.SelectedID
						bg, bd := tok.Card, tok.BorderSub
						if isSel {
							bg, bd = tok.AccentSoft, tok.Accent
						}
						kBg, kFg := outputKindBadgeColors(tok, doc.Kind)
						rowCtx := c.KeyInt(i)
						row := v.Column(rowCtx).Background(bg).Border(1, bd).Radius(6).PadX(10).PadY(8).Gap(4).Hit(v.ID(rowCtx), doc.ID).Children(func() {
							v.Row(c).Items(v.Center).Children(func() {
								Pill(c, outputKindLabel(doc.Kind), kBg, kFg)
								v.Spacer(c)
								v.Text(c, doc.UpdatedAt).FontSize(10).Color(tok.TextFaint)
							})
							v.Text(c, TruncateLabel(doc.Title, 24)).FontSize(13).Bold().Color(tok.Text)
							v.Text(c, TruncateLabel(doc.Summary, 32)).FontSize(11).Color(tok.TextMuted)
						})
						if row.Clicked() {
							st.SelectedID = doc.ID
							st.SlideIndex = 0
							st.EditingMD = false
							if act.OnSelectDoc != nil {
								act.OnSelectDoc(doc.ID)
							}
						}
					}
					if count == 0 {
						v.Column(c).Background(tok.CardAlt).Radius(6).Pad(12).Children(func() {
							v.Wrap(c, "暂无产出内容。可在「问答」中选择「生成 MD / 生成 PPT / 对比大纲」自动沉淀到此。").FontSize(12).Color(tok.TextMuted)
						})
					}
				})
			})
		})

		v.Column(c).Background(tok.Surface).Border(1, tok.BorderSub).Radius(tok.Radius).PadX(18).PadY(16).Gap(10).Grow(1).FillHeight().Children(func() {
			if selected == nil {
				v.Text(c, "选择左侧产出查看或导出").FontSize(15).Bold().Color(tok.Text)
				v.Wrap(c, "支持 Markdown 综述、可翻页 PPT 幻灯片（导出为 Marp Markdown）与多书对比大纲，均保留可点击的 [^n] 原典引文溯源。").FontSize(12).Color(tok.TextMuted)
				return
			}

			docCopy := *selected
			kBg, kFg := outputKindBadgeColors(tok, docCopy.Kind)

			v.Row(c).Items(v.Center).Children(func() {
				v.Column(c).Gap(4).Grow(1).Children(func() {
					v.Row(c).Gap(8).Items(v.Center).Children(func() {
						Pill(c, outputKindLabel(docCopy.Kind), kBg, kFg)
						v.Text(c, docCopy.UpdatedAt).FontSize(11).Color(tok.TextFaint)
					})
					v.Text(c, TruncateLabel(docCopy.Title, 42)).FontSize(18).Bold().Color(tok.Text)
				})
				v.Row(c).Gap(6).Items(v.Center).Children(func() {
					if docCopy.Kind == "md" {
						editLabel := "编辑"
						if st.EditingMD {
							editLabel = "预览"
						}
						if v.Button(c, editLabel).Small().Secondary().Clicked() {
							st.EditingMD = !st.EditingMD
							if st.EditingMD {
								st.EditBody = docCopy.Markdown
							}
						}
					}
					if v.Button(c, "导出文件").Small().Clicked() && act.OnExportDoc != nil {
						act.OnExportDoc(docCopy)
					}
					if v.Button(c, "删除").Small().Ghost().Clicked() && act.OnDeleteDoc != nil {
						act.OnDeleteDoc(docCopy.ID)
					}
				})
			})

			v.Divider(c)

			switch docCopy.Kind {
			case "ppt":
				if len(docCopy.Slides) == 0 {
					v.Text(c, "此幻灯片暂无页面。").FontSize(13).Color(tok.TextMuted)
					return
				}
				if st.SlideIndex < 0 {
					st.SlideIndex = 0
				}
				if st.SlideIndex >= len(docCopy.Slides) {
					st.SlideIndex = len(docCopy.Slides) - 1
				}
				sl := docCopy.Slides[st.SlideIndex]
				v.Scroll(c).Grow(1).Children(func() {
					v.Column(c).Gap(10).Children(func() {
						v.Column(c).Background(tok.Card).Border(1, tok.Border).Radius(tok.Radius).PadX(24).PadY(22).Gap(10).Height(320).Children(func() {
							v.Text(c, fmt.Sprintf("幻灯片 %d / %d", st.SlideIndex+1, len(docCopy.Slides))).FontSize(11).Color(tok.AccentText).Bold()
							v.Wrap(c, sl.Title).FontSize(20).Bold().Color(tok.Text)
							v.Divider(c)
							for _, b := range sl.Bullets {
								v.Wrap(c, "• "+b).FontSize(14).Color(tok.Text)
							}
							v.Spacer(c)
							if len(sl.Cites) > 0 {
								v.Flow(c).Gap(6).Children(func() {
									for ci, cid := range sl.Cites {
										anchorID := cid
										if v.Button(c.KeyInt(ci), "[^"+TruncateLabel(anchorID, 14)+"]").Small().Secondary().Clicked() {
											st.ActiveCite = anchorID
											if act.OnSelectCite != nil {
												act.OnSelectCite(anchorID)
											}
										}
									}
								})
							}
						})
						v.Row(c).Items(v.Center).Children(func() {
							if v.Button(c, "← 上一页").Small().Secondary().Clicked() && st.SlideIndex > 0 {
								st.SlideIndex--
							}
							v.Spacer(c)
							v.Text(c, fmt.Sprintf("第 %d 页 / 共 %d 页", st.SlideIndex+1, len(docCopy.Slides))).FontSize(12).Color(tok.TextMuted)
							v.Spacer(c)
							if v.Button(c, "下一页 →").Small().Secondary().Clicked() && st.SlideIndex < len(docCopy.Slides)-1 {
								st.SlideIndex++
							}
						})
						v.Column(c).Background(tok.CardAlt).Radius(tok.Radius).PadX(12).PadY(10).Gap(4).Children(func() {
							v.Text(c, "演讲备注").FontSize(11).Bold().Color(tok.TextMuted)
							v.Wrap(c, orDefault(sl.Notes, "（无备注）")).FontSize(12).Color(tok.Text)
						})
					})
				})

			case "outline":
				v.Scroll(c).Grow(1).Children(func() {
					v.Column(c).Gap(8).Children(func() {
						if len(docCopy.Rows) == 0 {
							v.Wrap(c, docCopy.Summary).FontSize(13).Color(tok.Text)
							return
						}
						for ri, r := range docCopy.Rows {
							row := r
							v.Column(c.KeyInt(ri)).Background(tok.Card).Border(1, tok.BorderSub).Radius(tok.Radius).PadX(12).PadY(10).Gap(6).Children(func() {
								v.Row(c).Items(v.Center).Children(func() {
									Pill(c, TruncateLabel(row.Section, 18), tok.BlueSoft, tok.Blue)
									v.Spacer(c)
									v.Text(c, TruncateLabel(row.Source, 24)).FontSize(11).Color(tok.TextFaint)
								})
								v.Wrap(c, row.Claim).FontSize(13).Bold().Color(tok.Text)
								v.Wrap(c, row.Support).FontSize(12).Color(tok.TextMuted)
							})
						}
					})
				})

			default: // "md"
				if st.EditingMD {
					v.TextArea(c, &st.EditBody, "", "编辑 Markdown...").Grow(1)
					v.Row(c).Children(func() {
						v.Spacer(c)
						if v.Button(c, "保存 Markdown").Clicked() {
							st.EditingMD = false
							if act.OnSaveMD != nil {
								act.OnSaveMD(docCopy.ID, st.EditBody)
							}
						}
					})
					return
				}
				v.Scroll(c).Grow(1).Children(func() {
					v.Column(c).Gap(10).Children(func() {
						v.Column(c).Background(tok.Card).Border(1, tok.BorderSub).Radius(tok.Radius).PadX(18).PadY(16).Children(func() {
							v.Wrap(c, orDefault(docCopy.Markdown, docCopy.Summary)).FontSize(13).Color(tok.Text)
						})
						if len(docCopy.Cites) > 0 {
							v.Flow(c).Gap(6).Children(func() {
								for ci, cid := range docCopy.Cites {
									anchorID := cid
									if v.Button(c.KeyInt(ci), "[^"+TruncateLabel(anchorID, 14)+"]").Small().Secondary().Clicked() {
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
		})
	})
}

func outputKindLabel(kind string) string {
	switch strings.ToLower(kind) {
	case "ppt":
		return "PPT 幻灯片"
	case "outline":
		return "对比大纲"
	default:
		return "Markdown"
	}
}

func outputKindBadgeColors(tok Tokens, kind string) (bg, fg gfx.Color) {
	switch strings.ToLower(kind) {
	case "ppt":
		return tok.PurpleSoft, tok.Purple
	case "outline":
		return tok.BlueSoft, tok.Blue
	default:
		return tok.GreenSoft, tok.Green
	}
}
