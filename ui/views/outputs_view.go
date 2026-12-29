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
	AnchorLabels   map[string]string
	FilterKind     string // "all" | "md" | "ppt" | "outline"
	FilterQuery    string
	Items          []OutputDoc
	SelectedID     string
	SlideIndex     int
	EditingMD      bool
	EditingStruct  bool
	EditBody       string
	EditSlideTitle string
	EditSlideLines string
	EditSlideNotes string
	EditRows       []OutlineRow
	ActiveCite     string
	DocMD          MarkdownBlockState
	Verify         *OutputVerifyState
	ExportFeedback *OutputExportFeedback
	PinboardCount  int
	Pinboard       []PinboardItem
	LeftTab        string // "list" | "pinboard"

	RenameOpen  bool
	RenameTitle string
	DeleteID    string
	DeleteTitle string

	// Emerald citation verification light-sweep animation (900ms one-shot).
	verifySweepActive bool
	verifySweepStart  float64
	verifySweepHas    bool
}

// TriggerVerifySweep starts the one-shot 900ms emerald verification light sweep over the studio paper.
func (st *OutputsViewState) TriggerVerifySweep() {
	if st == nil {
		return
	}
	st.verifySweepActive = true
	st.verifySweepHas = false
}

// IsSweepAnimating reports whether the verification light sweep is currently running.
func (st *OutputsViewState) IsSweepAnimating() bool {
	return st != nil && st.verifySweepActive
}

// OutputsActions wires Outputs Studio interactions to the app controller.
type OutputsActions struct {
	OnNewThread            func()
	OnSelectDoc            func(id string)
	OnSelectCite           func(anchorID string)
	OnSaveMD               func(id, markdown string)
	OnSaveDoc              func(doc OutputDoc)
	OnRenameDoc            func(id, title string)
	OnExportDoc            func(doc OutputDoc)
	OnExportPPTX           func(doc OutputDoc)
	OnExportMarp           func(doc OutputDoc)
	OnVerifyDoc            func(doc OutputDoc)
	OnDeleteDoc            func(id string)
	OnRevealPath           func(path string)
	OnGenerateFromPinboard func(kind string)
	OnRemovePin            func(id string)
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
		// Left studio rail (296px glass rail with Output List / Evidence Pinboard toggle).
		v.Column().Width(296).Shrink(0).Background(tok.GlassSidebar).PadX(14).PadY(16).Gap(10).FillHeight().Children(func() {
			if st.LeftTab == "" {
				st.LeftTab = "list"
			}
			v.Row().Background(tok.CardAlt).Radius(9).Pad(2).Gap(2).Children(func() {
				for _, lt := range []struct {
					key   string
					label string
				}{
					{"list", fmt.Sprintf("产出列表 (%d)", len(st.Items))},
					{"pinboard", fmt.Sprintf("证据板 (%d)", st.PinboardCount)},
				} {
					tab := lt
					active := st.LeftTab == tab.key
					bg, fg := tok.Clear, tok.TextMuted
					if active {
						bg, fg = tok.Elevated, tok.Text
					}
					v.Key("out-ltab:" + tab.key)
					b := v.Row().Grow(1).Justify(v.Center).Items(v.Center).Background(bg).Radius(7).PadY(5).Hit(v.ID(), tab.label)
					if active {
						b = b.Shadow(gfx.ShadowXS)
					}
					b = Interactive(tok, b)
					b.Children(func() {
						t := v.Text(tab.label).FontSize(11.5).Color(fg)
						if active {
							t.Weight(gfx.WeightSemibold)
						}
					})
					if b.Clicked() {
						st.LeftTab = tab.key
					}
				}
			})

			if st.LeftTab == "pinboard" {
				v.Scroll().Grow(1).Children(func() {
					v.Column().Gap(8).FillWidth().Children(func() {
						if len(st.Pinboard) == 0 {
							v.Wrap("在精读器或 Wiki 点击引文即可固定至此，方便一键汇总生成综述、大纲或演示文稿。").FontSize(12).Color(tok.TextMuted).Pad(8)
							return
						}
						for pi, p := range st.Pinboard {
							item := p
							v.Key("out-pin:" + orDefault(item.ID, strconv.Itoa(pi)))
							GlassSurface(tok, v.Column().Pad(12).Gap(5).FillWidth(), tok.GlassCard, 13).Children(func() {
								v.Row().Gap(6).Items(v.Center).Children(func() {
									v.Text(TruncateLabel(orDefault(item.BookTitle, item.Ref.BookID), 18)).FontSize(11.5).Weight(gfx.WeightSemibold).Color(tok.TextMuted).Grow(1).Ellipsis()
									if item.Ref.PageLabel != "" {
										v.Text("p." + item.Ref.PageLabel).FontSize(10.5).Mono().Color(tok.TextFaint)
									}
									if act.OnRemovePin != nil {
										if IconButton(tok, IconClose, "移出证据板").Clicked() {
											act.OnRemovePin(item.ID)
										}
									}
								})
								v.Wrap(TruncateLabel(orDefault(item.Ref.Exact, item.Note), 96)).FontSize(12.5).Color(tok.Text)
							})
						}
					})
				})
			} else {
				v.TextField(&st.FilterQuery, "筛选产出", "筛选产出标题...").FillWidth()
				kindKeys := make([]string, 0, len(outputKindFilters))
				kindLabels := make(map[string]string, len(outputKindFilters))
				for _, kf := range outputKindFilters {
					kindKeys = append(kindKeys, kf.Key)
					lbl := kf.Label
					if kf.Key == "all" {
						lbl = "全部类型"
					}
					kindLabels[kf.Key] = lbl
				}
				v.Select(&st.FilterKind, kindKeys, func(k string) string { return kindLabels[k] }).FillWidth()
				v.Row().Height(1).FillWidth().Background(tok.BorderSub)

				v.Scroll().Grow(1).Children(func() {
					v.Column().Gap(2).Children(func() {
						fq := strings.ToLower(strings.TrimSpace(st.FilterQuery))
						count := 0
						for i := range st.Items {
							doc := st.Items[i]
							if st.FilterKind != "all" && doc.Kind != st.FilterKind {
								continue
							}
							if fq != "" && !strings.Contains(strings.ToLower(doc.Title), fq) && !strings.Contains(strings.ToLower(doc.Summary), fq) {
								continue
							}
							count++
							isSel := doc.ID == st.SelectedID
							bg, fg := tok.Clear, tok.TextMuted
							if isSel {
								bg, fg = tok.AccentSoft, tok.Text
							}
							kBg, kFg := outputKindBadgeColors(tok, doc.Kind)
							v.KeyInt(i)
							row := Interactive(tok, v.Row().Background(bg).Radius(9).PadX(9).PadY(8).Gap(6).Items(v.Center).Hit(v.ID(), doc.ID)).Focus(v.Look{}.Ring(2, tok.Accent.WithAlpha(0.45)))
							if !isSel {
								row = row.Hover(v.Look{}.Background(tok.Hover))
							}
							row.Children(func() {
								Pill(outputKindShort(doc.Kind), kBg, kFg)
								lbl := v.Text(TruncateLabel(doc.Title, 18)).FontSize(12.5).Color(fg).Grow(1)
								if isSel {
									lbl.Weight(gfx.WeightSemibold)
								}
							})
							if row.Clicked() {
								st.SelectedID = doc.ID
								st.SlideIndex = 0
								st.EditingMD = false
								st.EditingStruct = false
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
			}

			// Compact pinboard generation actions remain reachable in both tabs.
			v.Row().Height(1).FillWidth().Background(tok.BorderSub)
			v.Column().Gap(5).Children(func() {
				disabled := st.PinboardCount == 0
				if v.Button("基于证据板生成综述").Small().Outline().FillWidth().Disabled(disabled).Clicked() && act.OnGenerateFromPinboard != nil {
					act.OnGenerateFromPinboard("md")
				}
				if v.Button("基于证据板生成大纲").Small().Outline().FillWidth().Disabled(disabled).Clicked() && act.OnGenerateFromPinboard != nil {
					act.OnGenerateFromPinboard("outline")
				}
			})
		})

		v.Row().Width(1).FillHeight().Background(tok.BorderSub)

		// Right presentation / markdown stage with emerald citation-verification light sweep.
		v.Scroll().Grow(1).FillHeight().Children(func() {
			v.Column().FillWidth().Items(v.Center).PadY(26).PadX(32).Children(func() {
				paper := PaperSurface(tok, v.Column().MaxWidth(840).FillWidth().PadX(48).PadY(36).Gap(18).Clip(), tok.RadiusCard)
				paper.DrawOver(func(dc *v.DrawContext) {
					drawVerifyLightSweep(tok, dc, st)
				})
				paper.Children(func() {
					if selected == nil {
						EmptyState(tok, IconOutputs, "选择左侧产出查看或导出",
							"支持长文报告、可翻页 PPT 幻灯片（可导出 .pptx 或幻灯片原稿）与多书对比大纲，均保留原典引文溯源。", func() {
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
							v.Spacer()
							if docCopy.Kind == "md" {
								editLabel := "编辑"
								if st.EditingMD {
									editLabel = "预览"
								}
								if v.Button(editLabel).XSmall().Ghost().Clicked() {
									st.EditingMD = !st.EditingMD
									if st.EditingMD {
										st.EditBody = docCopy.Markdown
									}
								}
							} else {
								editLabel := "编辑"
								if st.EditingStruct {
									editLabel = "预览"
								}
								if v.Button(editLabel).XSmall().Ghost().Clicked() {
									st.EditingStruct = !st.EditingStruct
									if st.EditingStruct {
										loadOutputStructEditor(st, docCopy)
									}
								}
							}
							if v.Button("重命名").Icon(IconEdit).XSmall().Ghost().Clicked() {
								st.RenameTitle = docCopy.Title
								st.RenameOpen = true
							}
							if v.Button("删除").XSmall().Ghost().Clicked() {
								st.DeleteID = docCopy.ID
								st.DeleteTitle = docCopy.Title
							}
						})
						SerifText(tok, TruncateLabel(docCopy.Title, 36), 22, 30, gfx.WeightBold, tok.Text, 2)
					})

					if fb := st.ExportFeedback; fb != nil && fb.OutputID == docCopy.ID {
						renderOutputExportFeedback(tok, fb, act.OnRevealPath)
					}

					if ver := st.Verify; ver != nil && ver.Checked && ver.OutputID == docCopy.ID {
						renderOutputVerification(tok, ver)
					}

					switch docCopy.Kind {
					case "ppt":
						if st.EditingStruct {
							renderPPTEditor(tok, st, docCopy, act)
							return
						}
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
						v.Column().Background(tok.Paper).Border(1, tok.BorderSub).Radius(16).Pad(32).Gap(14).MinHeight(300).Shadow(gfx.ShadowSM).Children(func() {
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
										lbl := outputCiteLabel(st.AnchorLabels, anchorID, ci)
										if CiteChipLabeled(tok, "scite:"+anchorID+strconv.Itoa(ci), anchorID, lbl, st.ActiveCite == anchorID, anchorID) {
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

						v.Column().Background(tok.CardAlt).Border(1, tok.BorderSub).Radius(12).PadX(14).PadY(10).Gap(4).Children(func() {
							v.Text("演讲备注").FontSize(11).Bold().Color(tok.TextMuted)
							v.Wrap(orDefault(sl.Notes, "（无备注）")).FontSize(12).Color(tok.TextMuted)
						})

					case "outline":
						if st.EditingStruct {
							renderOutlineEditor(tok, st, docCopy, act)
							return
						}
						if len(docCopy.Rows) == 0 {
							v.Wrap(docCopy.Summary).FontSize(13).Color(tok.Text)
							return
						}
						for ri, r := range docCopy.Rows {
							row := r
							v.KeyInt(ri)
							v.Column().Background(tok.Paper).Border(1, tok.BorderSub).Radius(12).PadX(14).PadY(12).Gap(6).Children(func() {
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
						v.Column().Background(tok.Paper).Radius(8).Gap(12).Children(func() {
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
										lbl := outputCiteLabel(st.AnchorLabels, anchorID, ci)
										if CiteChipLabeled(tok, "mcite:"+anchorID+strconv.Itoa(ci), anchorID, lbl, st.ActiveCite == anchorID, anchorID) {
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
	})
	renderOutputModals(tok, st, selected, act)
}

func loadOutputStructEditor(st *OutputsViewState, doc OutputDoc) {
	if doc.Kind == "ppt" {
		if len(doc.Slides) == 0 {
			st.EditSlideTitle = ""
			st.EditSlideLines = ""
			st.EditSlideNotes = ""
			return
		}
		if st.SlideIndex < 0 {
			st.SlideIndex = 0
		}
		if st.SlideIndex >= len(doc.Slides) {
			st.SlideIndex = len(doc.Slides) - 1
		}
		sl := doc.Slides[st.SlideIndex]
		st.EditSlideTitle = sl.Title
		st.EditSlideLines = strings.Join(sl.Bullets, "\n")
		st.EditSlideNotes = sl.Notes
		return
	}
	st.EditRows = append([]OutlineRow(nil), doc.Rows...)
}

func renderPPTEditor(tok Tokens, st *OutputsViewState, doc OutputDoc, act OutputsActions) {
	slides := append([]OutputSlide(nil), doc.Slides...)
	if len(slides) == 0 {
		slides = []OutputSlide{{Title: "新幻灯片", Bullets: []string{"要点"}}}
		st.SlideIndex = 0
		st.EditSlideTitle = slides[0].Title
		st.EditSlideLines = "要点"
		st.EditSlideNotes = ""
	}
	if st.SlideIndex >= len(slides) {
		st.SlideIndex = len(slides) - 1
	}
	v.Column().Background(tok.Card).Border(1, tok.Border).Radius(10).Pad(18).Gap(10).Children(func() {
		v.Row().Gap(6).Items(v.Center).Children(func() {
			v.Text(fmt.Sprintf("编辑幻灯片 %d / %d", st.SlideIndex+1, len(slides))).FontSize(12.5).Bold().Color(tok.Text).Grow(1)
			if v.Button("上一页").XSmall().Outline().Disabled(st.SlideIndex == 0).Clicked() {
				st.SlideIndex--
				loadOutputStructEditor(st, doc)
			}
			if v.Button("下一页").XSmall().Outline().Disabled(st.SlideIndex >= len(slides)-1).Clicked() {
				st.SlideIndex++
				loadOutputStructEditor(st, doc)
			}
			if v.Button("+ 新增页").XSmall().Outline().Clicked() {
				next := doc
				next.Slides = append(append([]OutputSlide(nil), slides...), OutputSlide{Title: fmt.Sprintf("第 %d 页", len(slides)+1), Bullets: []string{}})
				st.SlideIndex = len(next.Slides) - 1
				loadOutputStructEditor(st, next)
				if act.OnSaveDoc != nil {
					act.OnSaveDoc(next)
				}
			}
			if v.Button("删除当前页").XSmall().DangerOutline().Disabled(len(slides) <= 1).Clicked() {
				next := doc
				next.Slides = append(append([]OutputSlide(nil), slides[:st.SlideIndex]...), slides[st.SlideIndex+1:]...)
				if st.SlideIndex >= len(next.Slides) {
					st.SlideIndex = len(next.Slides) - 1
				}
				loadOutputStructEditor(st, next)
				if act.OnSaveDoc != nil {
					act.OnSaveDoc(next)
				}
			}
		})
		v.Text("页面标题").FontSize(11).Color(tok.TextMuted)
		v.TextField(&st.EditSlideTitle, "幻灯片标题", "输入页面标题...").FillWidth()
		v.Text("要点列表（每行一条）").FontSize(11).Color(tok.TextMuted)
		v.TextArea(&st.EditSlideLines, "幻灯片要点", "每行输入一条要点...").Height(150).FillWidth()
		v.Text("演讲备注").FontSize(11).Color(tok.TextMuted)
		v.TextArea(&st.EditSlideNotes, "演讲备注", "可选备注...").Height(80).FillWidth()
		v.Row().Children(func() {
			v.Spacer()
			if v.Button("保存幻灯片").Icon(IconCheck).Small().Clicked() {
				var bullets []string
				for _, line := range strings.Split(st.EditSlideLines, "\n") {
					if t := strings.TrimSpace(line); t != "" {
						bullets = append(bullets, t)
					}
				}
				nextSlides := append([]OutputSlide(nil), slides...)
				nextSlides[st.SlideIndex].Title = strings.TrimSpace(st.EditSlideTitle)
				nextSlides[st.SlideIndex].Bullets = bullets
				nextSlides[st.SlideIndex].Notes = st.EditSlideNotes
				next := doc
				next.Slides = nextSlides
				st.EditingStruct = false
				if act.OnSaveDoc != nil {
					act.OnSaveDoc(next)
				}
			}
		})
	})
}

func renderOutlineEditor(tok Tokens, st *OutputsViewState, doc OutputDoc, act OutputsActions) {
	if st.EditRows == nil {
		st.EditRows = append([]OutlineRow(nil), doc.Rows...)
	}
	v.Column().Background(tok.Card).Border(1, tok.Border).Radius(10).Pad(18).Gap(10).Children(func() {
		v.Row().Gap(8).Items(v.Center).Children(func() {
			v.Text(fmt.Sprintf("编辑对比大纲（%d 行）", len(st.EditRows))).FontSize(12.5).Bold().Color(tok.Text).Grow(1)
			if v.Button("+ 新增行").XSmall().Outline().Clicked() {
				st.EditRows = append(st.EditRows, OutlineRow{})
			}
		})
		for ri := range st.EditRows {
			idx := ri
			v.Key("out-row-edit:" + strconv.Itoa(idx))
			v.Column().Background(tok.CardAlt).Border(1, tok.BorderSub).Radius(8).Pad(10).Gap(6).Children(func() {
				v.Row().Gap(6).Items(v.Center).Children(func() {
					v.TextField(&st.EditRows[idx].Section, "章节/维度", "章节/维度").Grow(1)
					v.TextField(&st.EditRows[idx].Source, "来源", "原典来源").Grow(1)
					if v.Button("删除行").XSmall().Ghost().Clicked() {
						st.EditRows = append(append([]OutlineRow(nil), st.EditRows[:idx]...), st.EditRows[idx+1:]...)
					}
				})
				v.TextField(&st.EditRows[idx].Claim, "核心主张", "核心主张").FillWidth()
				v.TextField(&st.EditRows[idx].Support, "支撑依据", "支撑依据").FillWidth()
			})
		}
		v.Row().Children(func() {
			v.Spacer()
			if v.Button("保存大纲").Icon(IconCheck).Small().Clicked() {
				next := doc
				next.Rows = append([]OutlineRow(nil), st.EditRows...)
				st.EditingStruct = false
				if act.OnSaveDoc != nil {
					act.OnSaveDoc(next)
				}
			}
		})
	})
}

func renderOutputModals(tok Tokens, st *OutputsViewState, selected *OutputDoc, act OutputsActions) {
	if st.RenameOpen && selected != nil {
		submitRename := func() {
			title := strings.TrimSpace(st.RenameTitle)
			if title == "" {
				return
			}
			id := selected.ID
			st.RenameOpen = false
			if act.OnRenameDoc != nil {
				act.OnRenameDoc(id, title)
			}
		}
		v.Modal(&st.RenameOpen, "重命名产出", v.ModalSpec{Width: 420}, func() {
			v.Column().FillWidth().Gap(8).Children(func() {
				v.Text("输入新的产出标题").FontSize(12).Color(tok.TextMuted)
				field := v.TextField(&st.RenameTitle, "产出标题", "输入标题...").FillWidth()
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
	if strings.TrimSpace(st.DeleteID) != "" {
		open := true
		title := orDefault(st.DeleteTitle, st.DeleteID)
		v.Modal(&open, "删除产出", v.ModalSpec{Width: 420}, func() {
			v.Column().FillWidth().Gap(8).Children(func() {
				v.Wrap("确认删除产出「" + TruncateLabel(title, 36) + "」？").FontSize(13.5).Bold().Color(tok.Text)
				v.Wrap("删除后该产出文件无法恢复；原典书籍与对话记录会保留。").FontSize(12).Color(tok.TextMuted)
			})
		}, func() {
			if v.Button("取消").Small().Ghost().Clicked() {
				open = false
			}
			if v.Button("确认删除").Small().Danger().Clicked() {
				targetID := st.DeleteID
				st.DeleteID = ""
				st.DeleteTitle = ""
				open = false
				if act.OnDeleteDoc != nil {
					act.OnDeleteDoc(targetID)
				}
			}
		})
		if !open {
			st.DeleteID = ""
			st.DeleteTitle = ""
		}
	}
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

func outputCiteLabel(labels map[string]string, anchorID string, idx int) string {
	if labels != nil {
		if lbl := strings.TrimSpace(labels[anchorID]); lbl != "" {
			return lbl
		}
	}
	return fmt.Sprintf("[引文 %d]", idx+1)
}

func citationStatusBadge(tok Tokens, status string) (label string, bg, fg gfx.Color) {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "active":
		return "已核验", tok.DirectBg, tok.DirectFg
	case "needs_review":
		return "待复核", tok.WarnBg, tok.WarnFg
	case "orphaned":
		return "原段落未匹配", tok.DangerBg, tok.DangerFg
	case "source_removed":
		return "原书已移除", tok.DangerBg, tok.DangerFg
	case "missing":
		return "未找到原文", tok.DangerBg, tok.DangerFg
	default:
		s := strings.TrimSpace(status)
		if s == "" {
			s = "未核验"
		}
		return s, tok.CardAlt, tok.TextMuted
	}
}

func renderOutputExportFeedback(tok Tokens, fb *OutputExportFeedback, onReveal func(string)) {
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
			v.Text("文件已写入本地导出目录").FontSize(11.5).Color(tok.TextMuted).Grow(1)
			if strings.TrimSpace(fb.Path) != "" && onReveal != nil {
				if v.Button("打开目录").XSmall().Outline().Clicked() {
					onReveal(fb.Path)
				}
			}
		})
		if strings.TrimSpace(fb.Path) != "" {
			v.Wrap(fb.Path).FontSize(11.5).Mono().Color(tok.Text)
		}
		if strings.TrimSpace(fb.Warning) != "" {
			v.Wrap(fb.Warning).FontSize(11.5).Color(tok.WarnFg)
		}
	})
}

func drawVerifyLightSweep(tok Tokens, dc *v.DrawContext, st *OutputsViewState) {
	if dc == nil || st == nil || !st.verifySweepActive || dc.Rect.Width <= 0 || dc.Rect.Height <= 0 {
		return
	}
	if dc.Canvas.ReduceMotion() {
		st.verifySweepActive = false
		return
	}
	now := dc.Canvas.Now().Seconds()
	if !st.verifySweepHas || st.verifySweepStart > now {
		st.verifySweepStart = now
		st.verifySweepHas = true
	}
	elapsed := float32(now - st.verifySweepStart)
	const dur = 0.9
	if elapsed >= dur {
		st.verifySweepActive = false
		return
	}
	p := EaseCurveEmphasized(elapsed / dur)
	bandW := dc.Rect.Width * 0.34
	if bandW < 140 {
		bandW = 140
	}
	x := dc.Rect.X - bandW + (dc.Rect.Width+bandW)*p
	band := gfx.Rect{X: x, Y: dc.Rect.Y, Width: bandW, Height: dc.Rect.Height}
	dc.Canvas.FillGradient(band, 0, 105, []gfx.GradientStop{
		gfx.Stop(0, tok.Clear),
		gfx.Stop(0.5, tok.Green.WithAlpha(0.18)),
		gfx.Stop(1, tok.Clear),
	})
	dc.Canvas.RequestFrame()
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
				Pill("引文全部核验通过", tok.DirectBg, tok.DirectFg)
				v.Text(fmt.Sprintf("共 %d 条原典引文", len(ver.Items))).FontSize(11.5).Color(tok.TextMuted)
			})
		} else {
			v.Row().Gap(6).Items(v.Center).Children(func() {
				Pill("部分引文需复核", tok.WarnBg, tok.WarnFg)
				v.Text(fmt.Sprintf("共 %d 条引文，存在待核对项", len(ver.Items))).FontSize(11.5).Color(tok.TextMuted)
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
