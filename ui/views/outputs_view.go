package views

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/vivaui/viva/gfx"
	v "github.com/vivaui/viva/ui"
)

// CitationCheckItem is one verified citation in an output document.
type CitationCheckItem struct {
	AnchorID  string
	Status    string
	BookID    string
	PageLabel string
	Exact     string
}

// OutputVerifyState is the pre-export citation verification result for one output.
type OutputVerifyState struct {
	OutputID string
	Checked  bool
	Valid    bool
	Error    string
	Items    []CitationCheckItem
}

// OutputExportFeedback records the most recent export outcome for an output document.
type OutputExportFeedback struct {
	OutputID string
	Format   string
	Path     string
	OK       bool
	Warning  string
	Error    string
}

// OutputsViewState holds state for the Outputs Studio (MD / PPT / Outline).
type OutputsViewState struct {
	FilterKind     string // "all" | "md" | "ppt" | "outline"
	Items          []OutputDoc
	SelectedID     string
	SlideIndex     int
	EditingMD      bool
	EditBody       string
	ActiveCite     string
	DocMD          MarkdownBlockState
	Verify         *OutputVerifyState
	ExportFeedback *OutputExportFeedback
	PinboardCount  int
}

// OutputsActions wires Outputs Studio interactions to the app controller.
type OutputsActions struct {
	OnNewThread            func()
	OnSelectDoc            func(id string)
	OnSelectCite           func(anchorID string)
	OnSaveMD               func(id, markdown string)
	OnExportDoc            func(doc OutputDoc)
	OnExportPPTX           func(doc OutputDoc)
	OnExportMarp           func(doc OutputDoc)
	OnVerifyDoc            func(doc OutputDoc)
	OnDeleteDoc            func(id string)
	OnGenerateFromPinboard func(kind string)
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

// RenderOutputs renders the seamless 2-column Outputs Studio.
func RenderOutputs(tok Tokens, st *OutputsViewState, act OutputsActions) {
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

	v.Row().Grow(1).FillHeight().Children(func() {
		// Left list (236px, hairline right border).
		v.Column().Width(236).Shrink(0).Background(tok.Bg).Pad(12).Gap(8).FillHeight().Children(func() {
			v.Flow().Gap(4).Children(func() {
				for _, kf := range outputKindFilters {
					item := kf
					active := st.FilterKind == item.Key
					bg, fg := tok.Bg, tok.TextMuted
					if active {
						bg, fg = tok.Active, tok.Text
					}
					v.Key("of:" + item.Key)
					chip := v.Row().Background(bg).Radius(5).PadX(8).PadY(4).Hit(v.ID(), item.Label).Children(func() {
						t := v.Text(item.Label).FontSize(11).Color(fg)
						if active {
							t.Bold()
						}
					})
					if chip.Clicked() {
						st.FilterKind = item.Key
					}
				}
			})
			v.Row().Height(1).FillWidth().Background(tok.BorderSub)

			v.Column().Gap(4).Children(func() {
				v.Text(fmt.Sprintf("证据板 (%d)", st.PinboardCount)).FontSize(11).Color(tok.TextMuted)
				disabled := st.PinboardCount == 0
				if v.Button("基于证据板生成综述").Small().Outline().FillWidth().Disabled(disabled).Clicked() && act.OnGenerateFromPinboard != nil {
					act.OnGenerateFromPinboard("md")
				}
				if v.Button("基于证据板生成大纲").Small().Outline().FillWidth().Disabled(disabled).Clicked() && act.OnGenerateFromPinboard != nil {
					act.OnGenerateFromPinboard("outline")
				}
			})
			v.Row().Height(1).FillWidth().Background(tok.BorderSub)

			v.Scroll().Grow(1).Children(func() {
				v.Column().Gap(2).Children(func() {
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
						v.KeyInt(i)
						row := v.Row().Background(bg).Radius(6).PadX(8).PadY(8).Gap(6).Items(v.Center).Hit(v.ID(), doc.ID).Children(func() {
							Pill(outputKindShort(doc.Kind), kBg, kFg)
							lbl := v.Text(TruncateLabel(doc.Title, 18)).FontSize(12.5).Color(fg).Grow(1)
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
						v.Wrap("暂无产出内容。可在「问答」中生成 MD / PPT / 对比大纲。").FontSize(12).Color(tok.TextMuted).Pad(8)
					}
				})
			})
		})

		v.Row().Width(1).FillHeight().Background(tok.Border)

		// Right presentation / markdown stage.
		v.Scroll().Grow(1).FillHeight().Background(tok.Bg).Children(func() {
			v.Column().PadX(32).PadY(24).Gap(16).MaxWidth(780).Children(func() {
				if selected == nil {
					EmptyState(tok, IconOutputs, "选择左侧产出查看或导出",
						"支持 Markdown 综述、可翻页 PPT 幻灯片（导出为 Marp Markdown）与多书对比大纲，均保留原典引文溯源。", func() {
							if act.OnNewThread != nil {
								if v.Button("新建问答").Icon(IconPlus).Clicked() {
									act.OnNewThread()
								}
							}
						})
					return
				}

				docCopy := *selected
				kBg, kFg := outputKindBadgeColors(tok, docCopy.Kind)

				v.Column().Gap(8).Children(func() {
					v.Row().Gap(8).Items(v.Center).Children(func() {
						Pill(outputKindShort(docCopy.Kind), kBg, kFg)
						v.Text(TruncateLabel(docCopy.Title, 32)).FontSize(18).Bold().Color(tok.Text).Grow(1).Shrink(1).Ellipsis()
					})
					v.Flow().Gap(6).Items(v.Center).Children(func() {
						if docCopy.Kind == "md" {
							editLabel := "编辑"
							if st.EditingMD {
								editLabel = "预览"
							}
							if v.Button(editLabel).Small().Outline().Clicked() {
								st.EditingMD = !st.EditingMD
								if st.EditingMD {
									st.EditBody = docCopy.Markdown
								}
							}
						}
						if v.Button("核验引文").Small().Outline().Clicked() && act.OnVerifyDoc != nil {
							act.OnVerifyDoc(docCopy)
						}
						if docCopy.Kind == "ppt" {
							if v.Button("导出 .pptx").Icon(IconDownload).Small().Clicked() && act.OnExportPPTX != nil {
								act.OnExportPPTX(docCopy)
							}
							if v.Button("导出 Marp Markdown").Small().Outline().Clicked() && act.OnExportMarp != nil {
								act.OnExportMarp(docCopy)
							}
						} else if v.Button("导出文件").Icon(IconDownload).Small().Clicked() && act.OnExportDoc != nil {
							act.OnExportDoc(docCopy)
						}
						if v.Button("删除").Small().Ghost().Clicked() && act.OnDeleteDoc != nil {
							act.OnDeleteDoc(docCopy.ID)
						}
					})
				})

				if fb := st.ExportFeedback; fb != nil && fb.OutputID == docCopy.ID {
					renderOutputExportFeedback(tok, fb)
				}

				if ver := st.Verify; ver != nil && ver.Checked && ver.OutputID == docCopy.ID {
					renderOutputVerification(tok, ver)
				}

				switch docCopy.Kind {
				case "ppt":
					if len(docCopy.Slides) == 0 {
						v.Text("此幻灯片暂无页面。").FontSize(13).Color(tok.TextMuted)
						return
					}
					if st.SlideIndex < 0 {
						st.SlideIndex = 0
					}
					if st.SlideIndex >= len(docCopy.Slides) {
						st.SlideIndex = len(docCopy.Slides) - 1
					}
					sl := docCopy.Slides[st.SlideIndex]
					v.Column().Background(tok.Card).Border(1, tok.Border).Radius(12).Pad(28).Gap(14).MinHeight(300).Children(func() {
						v.Row().Height(3).FillWidth().Background(tok.Accent).Radius(2)
						v.Row().Items(v.Center).Children(func() {
							v.Text(fmt.Sprintf("SLIDE %d / %d", st.SlideIndex+1, len(docCopy.Slides))).FontSize(11).Mono().Color(tok.TextFaint).Grow(1)
							v.Row().Gap(4).Items(v.Center).Children(func() {
								for di := range docCopy.Slides {
									dcCol := tok.Border
									if di == st.SlideIndex {
										dcCol = tok.Accent
									}
									StatusDot(dcCol)
								}
							})
						})
						v.Wrap(sl.Title).FontSize(22).Bold().Color(tok.Text)
						v.Row().Height(1).FillWidth().Background(tok.BorderSub)
						v.Column().Gap(10).Grow(1).Children(func() {
							for _, b := range sl.Bullets {
								v.Row().Gap(8).Items(v.Start).Children(func() {
									v.Text("•").FontSize(14).Bold().Color(tok.Accent)
									v.Wrap(b).FontSize(14).Color(tok.Text).Grow(1)
								})
							}
						})
						if len(sl.Cites) > 0 {
							v.Flow().Gap(6).Children(func() {
								for ci, cid := range sl.Cites {
									anchorID := cid
									if CiteChip(tok, "scite:"+anchorID+strconv.Itoa(ci), anchorID, st.ActiveCite == anchorID) {
										st.ActiveCite = anchorID
										if act.OnSelectCite != nil {
											act.OnSelectCite(anchorID)
										}
									}
								}
							})
						}
					})

					v.Row().Items(v.Center).Children(func() {
						if v.Button("← 上一页").Small().Outline().Clicked() && st.SlideIndex > 0 {
							st.SlideIndex--
						}
						v.Spacer()
						v.Text(fmt.Sprintf("%d / %d", st.SlideIndex+1, len(docCopy.Slides))).FontSize(12).Mono().Color(tok.TextMuted)
						v.Spacer()
						if v.Button("下一页 →").Small().Outline().Clicked() && st.SlideIndex < len(docCopy.Slides)-1 {
							st.SlideIndex++
						}
					})

					v.Column().Background(tok.CardAlt).Border(1, tok.BorderSub).Radius(8).PadX(14).PadY(10).Gap(4).Children(func() {
						v.Text("演讲备注").FontSize(11).Bold().Color(tok.TextMuted)
						v.Wrap(orDefault(sl.Notes, "（无备注）")).FontSize(12).Color(tok.TextMuted)
					})

				case "outline":
					if len(docCopy.Rows) == 0 {
						v.Wrap(docCopy.Summary).FontSize(13).Color(tok.Text)
						return
					}
					for ri, r := range docCopy.Rows {
						row := r
						v.KeyInt(ri)
						v.Column().Background(tok.Card).Border(1, tok.Border).Radius(8).PadX(14).PadY(10).Gap(6).Children(func() {
							v.Row().Items(v.Center).Children(func() {
								Pill(TruncateLabel(row.Section, 18), tok.SynthBg, tok.SynthFg)
								v.Spacer()
								v.Text(TruncateLabel(row.Source, 24)).FontSize(11).Color(tok.TextFaint)
							})
							v.Wrap(row.Claim).FontSize(13.5).Bold().Color(tok.Text)
							v.Wrap(row.Support).FontSize(12.5).Color(tok.TextMuted)
						})
					}

				default: // "md"
					if st.EditingMD {
						v.TextArea(&st.EditBody, "Markdown 产出", "编辑 Markdown...").Mono().MonoFace(tok.MonoFace).Height(380).FillWidth()
						v.Row().Children(func() {
							v.Spacer()
							if v.Button("保存 Markdown").Icon(IconCheck).Clicked() {
								st.EditingMD = false
								if act.OnSaveMD != nil {
									act.OnSaveMD(docCopy.ID, st.EditBody)
								}
							}
						})
						return
					}
					v.Column().Background(tok.Card).Border(1, tok.Border).Radius(10).Pad(24).Gap(12).Children(func() {
						RenderMarkdownBlock(tok, &st.DocMD, "产出文档", orDefault(docCopy.Markdown, docCopy.Summary), MarkdownBlockOpts{
							OnClickCite: func(anchorID string) {
								st.ActiveCite = anchorID
								if act.OnSelectCite != nil {
									act.OnSelectCite(anchorID)
								}
							},
						})
						if len(docCopy.Cites) > 0 {
							v.Flow().Gap(6).Children(func() {
								for ci, cid := range docCopy.Cites {
									anchorID := cid
									if CiteChip(tok, "mcite:"+anchorID+strconv.Itoa(ci), anchorID, st.ActiveCite == anchorID) {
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

func citationStatusBadge(tok Tokens, status string) (label string, bg, fg gfx.Color) {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "active":
		return "active · 已核验", tok.DirectBg, tok.DirectFg
	case "needs_review":
		return "needs_review · 待复核", tok.WarnBg, tok.WarnFg
	case "orphaned":
		return "orphaned · 已孤立", tok.DangerBg, tok.DangerFg
	case "source_removed":
		return "source_removed · 来源已移除", tok.DangerBg, tok.DangerFg
	case "missing":
		return "missing · 未找到锚点", tok.DangerBg, tok.DangerFg
	default:
		s := strings.TrimSpace(status)
		if s == "" {
			s = "unknown"
		}
		return s, tok.CardAlt, tok.TextMuted
	}
}

func renderOutputExportFeedback(tok Tokens, fb *OutputExportFeedback) {
	v.Key("out-export-feedback")
	if !fb.OK {
		v.Column().Background(tok.DangerBg).Border(1, tok.DangerFg).Radius(8).PadX(12).PadY(9).Gap(4).Children(func() {
			v.Text("导出失败：" + orDefault(fb.Error, "未知错误")).FontSize(12).Bold().Color(tok.DangerFg)
		})
		return
	}
	v.Column().Background(tok.CardAlt).Border(1, tok.BorderSub).Radius(8).PadX(12).PadY(9).Gap(5).Children(func() {
		v.Row().Gap(6).Items(v.Center).Children(func() {
			Pill("已导出 "+orDefault(fb.Format, "文件"), tok.DirectBg, tok.DirectFg)
			v.Text("文件已写入本地导出目录").FontSize(11.5).Color(tok.TextMuted)
		})
		if strings.TrimSpace(fb.Path) != "" {
			v.Wrap(fb.Path).FontSize(11.5).Mono().Color(tok.Text)
		}
		if strings.TrimSpace(fb.Warning) != "" {
			v.Wrap(fb.Warning).FontSize(11.5).Color(tok.WarnFg)
		}
	})
}

func renderOutputVerification(tok Tokens, ver *OutputVerifyState) {
	v.Key("out-verify")
	v.Column().Background(tok.CardAlt).Border(1, tok.BorderSub).Radius(8).PadX(12).PadY(9).Gap(6).Children(func() {
		if strings.TrimSpace(ver.Error) != "" {
			v.Text("引文核验失败：" + ver.Error).FontSize(12).Color(tok.DangerFg)
			return
		}
		if len(ver.Items) == 0 {
			v.Row().Gap(6).Items(v.Center).Children(func() {
				Pill("无可核验引用", tok.Card, tok.TextMuted)
				v.Text("此产出暂未引用原典锚点。").FontSize(11.5).Color(tok.TextMuted)
			})
			return
		}
		if ver.Valid {
			v.Row().Gap(6).Items(v.Center).Children(func() {
				Pill("引文核验通过 · 全部 active", tok.DirectBg, tok.DirectFg)
				v.Text(fmt.Sprintf("共 %d 条原典引文", len(ver.Items))).FontSize(11.5).Color(tok.TextMuted)
			})
		} else {
			v.Row().Gap(6).Items(v.Center).Children(func() {
				Pill("引文需复核", tok.WarnBg, tok.WarnFg)
				v.Text(fmt.Sprintf("共 %d 条引文，存在非 active 状态", len(ver.Items))).FontSize(11.5).Color(tok.TextMuted)
			})
		}
		v.Column().Gap(4).Children(func() {
			for i, item := range ver.Items {
				ci := item
				v.KeyInt(i)
				label, bg, fg := citationStatusBadge(tok, ci.Status)
				v.Row().Gap(6).Items(v.Center).Children(func() {
					Pill(label, bg, fg)
					v.Text(TruncateLabel(orDefault(ci.AnchorID, "(空锚点)"), 28)).FontSize(11.5).Mono().Color(tok.Text).Shrink(1)
					if ci.PageLabel != "" {
						v.Text("p." + ci.PageLabel).FontSize(11).Color(tok.TextFaint)
					}
					if ci.Exact != "" {
						v.Text(TruncateLabel(ci.Exact, 28)).FontSize(11).Color(tok.TextMuted).Grow(1).Ellipsis()
					}
				})
			}
		})
	})
}
