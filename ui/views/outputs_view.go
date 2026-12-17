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
	{"ppt", "PPT"},
	{"md", "MD 报告"},
	{"outline", "大纲"},
}

// RenderOutputs renders the seamless 2-column Outputs Studio matching ardea-workbench-b.html.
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

	v.Row(c).Grow(1).FillHeight().Children(func() {
		// Left list (236px, hairline right border).
		v.Column(c).Width(236).Shrink(0).Background(tok.Bg).Pad(12).Gap(8).FillHeight().Children(func() {
			v.Flow(c).Gap(4).Children(func() {
				for _, kf := range outputKindFilters {
					item := kf
					active := st.FilterKind == item.Key
					bg, fg := tok.Bg, tok.TextMuted
					if active {
						bg, fg = tok.Active, tok.Text
					}
					fCtx := c.Key("of:" + item.Key)
					chip := v.Row(fCtx).Background(bg).Radius(5).PadX(8).PadY(4).Hit(v.ID(fCtx), item.Label).Children(func() {
						t := v.Text(c, item.Label).FontSize(11).Color(fg)
						if active {
							t.Bold()
						}
					})
					if chip.Clicked() {
						st.FilterKind = item.Key
					}
				}
			})
			v.Row(c).Height(1).FillWidth().Background(tok.BorderSub)

			v.Scroll(c).Grow(1).Children(func() {
				v.Column(c).Gap(2).Children(func() {
					count := 0
					for i := range st.Items {
						doc := st.Items[i]
						if st.FilterKind != "all" && doc.Kind != st.FilterKind {
							continue
						}
						count++
						isSel := doc.ID == st.SelectedID
						bg, fg := tok.Bg, tok.TextMuted
						if isSel {
							bg, fg = tok.Active, tok.Text
						}
						kBg, kFg := outputKindBadgeColors(tok, doc.Kind)
						rowCtx := c.KeyInt(i)
						row := v.Row(rowCtx).Background(bg).Radius(6).PadX(8).PadY(8).Gap(6).Items(v.Center).Hit(v.ID(rowCtx), doc.ID).Children(func() {
							Pill(c, outputKindShort(doc.Kind), kBg, kFg)
							lbl := v.Text(c, TruncateLabel(doc.Title, 18)).FontSize(12.5).Color(fg).Grow(1)
							if isSel {
								lbl.Bold()
							}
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
						v.Wrap(c, "暂无产出内容。可在「问答」中生成 MD / PPT / 对比大纲。").FontSize(12).Color(tok.TextMuted).Pad(8)
					}
				})
			})
		})

		v.Row(c).Width(1).FillHeight().Background(tok.Border)

		// Right presentation / markdown stage.
		v.Scroll(c).Grow(1).FillHeight().Background(tok.Bg).Children(func() {
			v.Column(c).PadX(28).PadY(22).Gap(14).MaxWidth(760).Children(func() {
				if selected == nil {
					v.Text(c, "选择左侧产出查看或导出").FontSize(16).Bold().Color(tok.Text)
					v.Wrap(c, "支持 Markdown 综述、可翻页 PPT 幻灯片（导出为 Marp Markdown）与多书对比大纲，均保留可点击的 [^n] 原典引文溯源。").FontSize(13).Color(tok.TextMuted)
					return
				}

				docCopy := *selected
				kBg, kFg := outputKindBadgeColors(tok, docCopy.Kind)

				v.Row(c).Gap(8).Items(v.Center).Children(func() {
					Pill(c, outputKindShort(docCopy.Kind), kBg, kFg)
					v.Text(c, TruncateLabel(docCopy.Title, 32)).FontSize(18).Bold().Color(tok.Text).Grow(1)
					if docCopy.Kind == "md" {
						editLabel := "编辑"
						if st.EditingMD {
							editLabel = "预览"
						}
						if v.Button(c, editLabel).Small().Outline().Clicked() {
							st.EditingMD = !st.EditingMD
							if st.EditingMD {
								st.EditBody = docCopy.Markdown
							}
						}
					}
					if v.Button(c, "导出文件").Icon(IconDownload).Small().Clicked() && act.OnExportDoc != nil {
						act.OnExportDoc(docCopy)
					}
					if v.Button(c, "删除").Small().Ghost().Clicked() && act.OnDeleteDoc != nil {
						act.OnDeleteDoc(docCopy.ID)
					}
				})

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
					v.Column(c).Background(tok.Card).Border(1, tok.Border).Radius(12).Pad(28).Gap(12).Height(340).Children(func() {
						v.Text(c, fmt.Sprintf("SLIDE %d / %d", st.SlideIndex+1, len(docCopy.Slides))).FontSize(11).Mono().Color(tok.TextFaint)
						v.Wrap(c, sl.Title).FontSize(22).Bold().Color(tok.Text)
						v.Row(c).Height(1).FillWidth().Background(tok.BorderSub)
						v.Column(c).Gap(10).Grow(1).Children(func() {
							for _, b := range sl.Bullets {
								v.Row(c).Gap(8).Items(v.Start).Children(func() {
									v.Text(c, "•").FontSize(14).Bold().Color(tok.Accent)
									v.Wrap(c, b).FontSize(14).Color(tok.Text).Grow(1)
								})
							}
						})
						if len(sl.Cites) > 0 {
							v.Flow(c).Gap(6).Children(func() {
								for ci, cid := range sl.Cites {
									anchorID := cid
									cCtx := c.Key("scite:" + anchorID + fmtInt(ci))
									chip := v.Row(cCtx).Background(tok.CardAlt).Border(1, tok.Border).Radius(4).PadX(6).PadY(2).Hit(v.ID(cCtx), anchorID).Children(func() {
										v.Text(c, "[^"+TruncateLabel(anchorID, 12)+"]").FontSize(11).Mono().Bold().Color(tok.AccentText)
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

					v.Row(c).Items(v.Center).Children(func() {
						if v.Button(c, "← 上一页").Small().Outline().Clicked() && st.SlideIndex > 0 {
							st.SlideIndex--
						}
						v.Spacer(c)
						v.Text(c, fmt.Sprintf("%d / %d", st.SlideIndex+1, len(docCopy.Slides))).FontSize(12).Mono().Color(tok.TextMuted)
						v.Spacer(c)
						if v.Button(c, "下一页 →").Small().Outline().Clicked() && st.SlideIndex < len(docCopy.Slides)-1 {
							st.SlideIndex++
						}
					})

					v.Column(c).Background(tok.CardAlt).Border(1, tok.BorderSub).Radius(8).PadX(14).PadY(10).Gap(4).Children(func() {
						v.Text(c, "演讲备注").FontSize(11).Bold().Color(tok.TextMuted)
						v.Wrap(c, orDefault(sl.Notes, "（无备注）")).FontSize(12).Color(tok.TextMuted)
					})

				case "outline":
					if len(docCopy.Rows) == 0 {
						v.Wrap(c, docCopy.Summary).FontSize(13).Color(tok.Text)
						return
					}
					for ri, r := range docCopy.Rows {
						row := r
						v.Column(c.KeyInt(ri)).Background(tok.Card).Border(1, tok.Border).Radius(8).PadX(14).PadY(10).Gap(6).Children(func() {
							v.Row(c).Items(v.Center).Children(func() {
								Pill(c, TruncateLabel(row.Section, 18), tok.SynthBg, tok.SynthFg)
								v.Spacer(c)
								v.Text(c, TruncateLabel(row.Source, 24)).FontSize(11).Color(tok.TextFaint)
							})
							v.Wrap(c, row.Claim).FontSize(13.5).Bold().Color(tok.Text)
							v.Wrap(c, row.Support).FontSize(12.5).Color(tok.TextMuted)
						})
					}

				default: // "md"
					if st.EditingMD {
						v.TextArea(c, &st.EditBody, "", "编辑 Markdown...").Height(380)
						v.Row(c).Children(func() {
							v.Spacer(c)
							if v.Button(c, "保存 Markdown").Icon(IconCheck).Clicked() {
								st.EditingMD = false
								if act.OnSaveMD != nil {
									act.OnSaveMD(docCopy.ID, st.EditBody)
								}
							}
						})
						return
					}
					v.Column(c).Background(tok.Card).Border(1, tok.Border).Radius(10).Pad(20).Gap(10).Children(func() {
						v.Wrap(c, orDefault(docCopy.Markdown, docCopy.Summary)).FontSize(13.5).Color(tok.Text)
						if len(docCopy.Cites) > 0 {
							v.Flow(c).Gap(6).Children(func() {
								for ci, cid := range docCopy.Cites {
									anchorID := cid
									cCtx := c.Key("mcite:" + anchorID + fmtInt(ci))
									chip := v.Row(cCtx).Background(tok.CardAlt).Border(1, tok.Border).Radius(4).PadX(6).PadY(2).Hit(v.ID(cCtx), anchorID).Children(func() {
										v.Text(c, "[^"+TruncateLabel(anchorID, 12)+"]").FontSize(11).Mono().Bold().Color(tok.AccentText)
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
				}
			})
		})
	})
}

func outputKindShort(kind string) string {
	switch strings.ToLower(kind) {
	case "ppt":
		return "PPT"
	case "outline":
		return "大纲"
	default:
		return "MD"
	}
}

func outputKindBadgeColors(tok Tokens, kind string) (bg, fg gfx.Color) {
	switch strings.ToLower(kind) {
	case "ppt":
		return tok.WarnBg, tok.WarnFg
	case "outline":
		return tok.SynthBg, tok.SynthFg
	default:
		return tok.DirectBg, tok.DirectFg
	}
}
