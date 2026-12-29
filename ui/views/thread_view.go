package views

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/Lan-zk/ardea/internal/model"
	"github.com/vivaui/viva/gfx"
	v "github.com/vivaui/viva/ui"
)

// PreflightInfo summarizes a local-only preflight probe before sending a question.
type PreflightInfo struct {
	TotalHits          int
	TagCounts          map[string]int
	CrossDomainWarning string
	OutOfScopeCount    int
}

// ModelChoice represents a selectable reasoning/chat model in the Thread composer.
type ModelChoice struct {
	ID    string
	Label string
}

// BookChoice represents a library book scope filter in the Thread composer.
type BookChoice struct {
	ID    string
	Title string
}

// ThreadSyntopicalCell is one work's comparative position for an issue row.
type ThreadSyntopicalCell struct {
	WorkID    string
	BookTitle string
	Status    string
	Label     string
	Reason    string
	AnchorIDs []string
}

// ThreadSyntopicalIssue groups cross-book positions for one comparative issue.
type ThreadSyntopicalIssue struct {
	Issue string
	Terms []string
	Cells []ThreadSyntopicalCell
}

// ThreadSyntopicalMatrix renders an ephemeral cross-book comparison table in Thread.
type ThreadSyntopicalMatrix struct {
	Question       string
	ScopeBookCount int
	Issues         []ThreadSyntopicalIssue
	NeutralTerms   []string
}

// ThreadViewState holds state for the Codex-style Q&A Thread workspace.
type ThreadViewState struct {
	AnchorLabels    map[string]string
	ThreadID        string
	Title           string
	BookNames       []string
	Messages        []ThreadMessage
	SyntopicalByMsg map[string]*ThreadSyntopicalMatrix
	Input           string
	OutputMode      string // "chat" | "md" | "ppt" | "outline"
	SelectedModel   string
	ModelOptions    []ModelChoice
	SelectedBookID  string
	BookChoices     []BookChoice
	Busy            bool
	BusyNote        string
	ActiveCite      string
	ScopeLabel      string
	OutOfScopeHints []string

	// Multi-select scope picker, pinboard evidence mode, and preflight probe.
	ScopeOpen        bool
	Scope            model.Scope
	ScopeShelfIDs    []string
	TagChoices       []string
	ProfileChoices   []string
	ShelfChoices     []ShelfOption
	SelectedEvidence []QueryRef
	Preflight        *PreflightInfo
	QueryRefStatus   map[string]string

	ActiveTurnIdx     int
	pendingScrollTurn int
	hasPendingScroll  bool
	turnY             []float32
	mdBlocks          map[string]*MarkdownBlockState

	StreamingText       string
	StreamingModel      string
	StreamingTrace      []AgentTraceStep
	StreamingActiveTool string
	TraceExpanded       map[string]bool

	Pinned         bool
	Archived       bool
	headerMenuOpen bool

	Depth        string // "" | "standard" | "fast" | "deep"
	EditingMsgID string
	EditMsgText  string
}

// ThreadActions wires Q&A Thread interactions to the app controller.
type ThreadActions struct {
	OnSend            func(prompt, outputMode, model, bookID string)
	OnStop            func()
	OnNewThread       func()
	OnSelectCite      func(anchorID string)
	OnOpenWikiLink    func(slug string)
	OnOpenOutput      func(outputID string)
	OnSaveToWiki      func(msg ThreadMessage)
	OnSelectQueryRef  func(ref QueryRef)
	OnPreflight       func()
	OnClearEvidence   func()
	OnRenameThread    func()
	OnTogglePin       func()
	OnToggleArchive   func()
	OnExportThread    func()
	OnDeleteThread    func()
	OnCopyMessage     func(msg ThreadMessage)
	OnRegenerateLast  func()
	OnEditAndRerun    func(msgID, newPrompt string)
	OnDeleteTurn      func(msgID string)
	OnDepthChange     func(depth string)
	OnModelChange     func(model string)
	OnScopeChanged    func()
	OnClearFocusScope func()
}

var threadDepthOptions = []string{"standard", "fast", "deep"}

func threadDepthLabel(d string) string {
	switch d {
	case "fast":
		return "快速检索"
	case "deep":
		return "深度编研"
	default:
		return "标准检索"
	}
}

var threadOutputModes = []struct {
	Key   string
	Label string
}{
	{"chat", "原典问答"},
	{"syntopical", "跨书对比表"},
	{"md", "生成长文报告"},
	{"ppt", "制作 PPT 幻灯片"},
	{"outline", "整理对比大纲"},
}

var threadStarterPrompts = []string{
	"梳理当前书库中最核心的三个概念与争议",
	"对比不同作者在核心命题上的立场分歧",
	"生成一份带原典引文标注的专题综述大纲",
}

// RequestTurnJump queues a programmatic scroll jump to user turn index idx.
func (st *ThreadViewState) RequestTurnJump(idx int) {
	if idx < 0 {
		idx = 0
	}
	st.ActiveTurnIdx = idx
	st.pendingScrollTurn = idx
	st.hasPendingScroll = true
}

func (st *ThreadViewState) mdState(msgID string) *MarkdownBlockState {
	if st.mdBlocks == nil {
		st.mdBlocks = make(map[string]*MarkdownBlockState)
	}
	b, ok := st.mdBlocks[msgID]
	if !ok {
		b = &MarkdownBlockState{}
		st.mdBlocks[msgID] = b
	}
	return b
}

// RenderThread renders the Codex-style centered Q&A conversation stream,
// rounded composer with model & book selectors, and left vertical turn rhythm bar.
func RenderThread(tok Tokens, st *ThreadViewState, act ThreadActions) {
	if st.OutputMode == "" {
		st.OutputMode = "chat"
	}
	if len(st.ModelOptions) == 0 {
		st.ModelOptions = []ModelChoice{{ID: "", Label: "默认模型 (Auto)"}}
	}
	if len(st.BookChoices) == 0 {
		st.BookChoices = []BookChoice{{ID: "", Title: "全部书目"}}
	}

	type turnRef struct {
		msgID   string
		preview string
	}
	var turns []turnRef
	for _, m := range st.Messages {
		if m.Role == "user" {
			turns = append(turns, turnRef{msgID: m.ID, preview: m.Text})
		}
	}
	if st.ActiveTurnIdx >= len(turns) {
		st.ActiveTurnIdx = max(0, len(turns)-1)
	}

	modelIDs, modelLabelFn := modelSelectArgs(st.ModelOptions, &st.SelectedModel)
	_, bookLabelFn := bookSelectArgs(st.BookChoices, &st.SelectedBookID)
	lastAssistantIdx := -1
	for i, m := range st.Messages {
		if m.Role == "assistant" {
			lastAssistantIdx = i
		}
	}

	v.Row().Background(tok.Bg).Grow(1).FillHeight().Children(func() {
		// Left Codex-style vertical turn rhythm bar (appears progressively once >= 2 user turns exist).
		if len(turns) >= 2 {
			v.Column().Width(30).Shrink(0).FillHeight().Justify(v.Center).Items(v.Center).PadY(24).Gap(3).Children(func() {
				for ti, tr := range turns {
					turnIdx := ti
					turnItem := tr
					active := st.ActiveTurnIdx == turnIdx
					barW := float32(10)
					barH := float32(3)
					barCol := tok.Border
					if active {
						barW = 18
						barH = 4
						barCol = tok.Accent
					}
					v.Key("tick:" + orDefault(turnItem.msgID, strconv.Itoa(turnIdx)))
					tip := fmt.Sprintf("第 %d 轮 · %s", turnIdx+1, TruncateLabel(turnItem.preview, 26))
					tick := v.Row().Width(24).PadY(3).Justify(v.Center).Items(v.Center).
						Hit(v.ID(), tip).
						Tooltip(tip).
						Children(func() {
							v.Row().Width(barW).Height(barH).Radius(999).Background(barCol)
						})
					if tick.Clicked() {
						st.RequestTurnJump(turnIdx)
					}
				}
			})

			v.Row().Width(1).FillHeight().Background(tok.BorderSub)
		}

		// Centered conversation stream + floating rounded composer.
		v.Column().Grow(1).FillHeight().Children(func() {
			// Compact Thread header bar with status pills and management actions.
			var totalUSD float64
			for _, m := range st.Messages {
				totalUSD += m.SpentUSD
			}
			v.Row().FillWidth().PadX(24).PadY(12).Gap(8).Items(v.Center).Children(func() {
				v.Text(TruncateLabel(orDefault(st.Title, "新对话"), 34)).FontSize(15).Weight(gfx.WeightSemibold).Color(tok.Text).Grow(1).Shrink(1).Ellipsis()
				if st.Pinned {
					Pill("置顶", tok.AccentSoft, tok.AccentText)
				}
				if st.Archived {
					Pill("已归档", tok.WarnBg, tok.WarnFg)
					if v.Button("取消归档").XSmall().Outline().Clicked() && act.OnToggleArchive != nil {
						act.OnToggleArchive()
					}
				}
				if v.Button("导出文章").Icon(IconDownload).XSmall().Ghost().Disabled(len(st.Messages) == 0).Tooltip("导出整段对话为 Markdown").Clicked() && act.OnExportThread != nil {
					act.OnExportThread()
				}
				v.Key("thread-header-more")
				hdrMenuBtn := IconButton(tok, IconMore, "对话操作")
				if hdrMenuBtn.Clicked() {
					st.headerMenuOpen = !st.headerMenuOpen
				}
				v.Menu(hdrMenuBtn, &st.headerMenuOpen, func(menu *v.MenuItems) {
					if menu.Item("重命名").Icon(IconEdit).Clicked() && act.OnRenameThread != nil {
						act.OnRenameThread()
					}
					pinLabel := "置顶对话"
					if st.Pinned {
						pinLabel = "取消置顶"
					}
					if menu.Item(pinLabel).Icon(IconPin).Clicked() && act.OnTogglePin != nil {
						act.OnTogglePin()
					}
					archLabel := "归档对话"
					if st.Archived {
						archLabel = "取消归档"
					}
					if menu.Item(archLabel).Icon(IconArchive).Clicked() && act.OnToggleArchive != nil {
						act.OnToggleArchive()
					}
					if menu.Item("导出 Markdown").Icon(IconDownload).Disabled(len(st.Messages) == 0).Clicked() && act.OnExportThread != nil {
						act.OnExportThread()
					}
					menu.Separator()
					if menu.Item("删除对话").Icon(IconTrash).Destructive().Clicked() && act.OnDeleteThread != nil {
						act.OnDeleteThread()
					}
					if totalUSD > 0 {
						menu.Separator()
						menu.Label(fmt.Sprintf("累计花费约 $%.4f", totalUSD))
					}
				})
			})
			v.Row().Height(1).FillWidth().Background(tok.BorderSub)

			scrollBox := v.Scroll().Grow(1).FillWidth()
			ss := scrollBox.ScrollState()
			if st.hasPendingScroll {
				if st.pendingScrollTurn >= 0 && st.pendingScrollTurn < len(st.turnY) {
					target := st.turnY[st.pendingScrollTurn] - 16
					if target < 0 {
						target = 0
					}
					ss.ScrollTo(target)
				}
				st.hasPendingScroll = false
			} else if len(st.turnY) > 0 && ss.Content > ss.Viewport {
				for ti := len(st.turnY) - 1; ti >= 0; ti-- {
					if ss.Offset+64 >= st.turnY[ti] {
						st.ActiveTurnIdx = ti
						break
					}
				}
			}

			var newTurnY []float32
			var streamBox v.Box
			var turnBoxes []v.Box

			scrollBox.Children(func() {
				v.Column().FillWidth().Items(v.Center).Children(func() {
					streamBox = v.Column().MaxWidth(760).FillWidth().PadX(28).PadY(26).Gap(20).Children(func() {
						if len(st.Messages) == 0 {
							heroCard := PaperSurface(tok, v.Column().MaxWidth(600).FillWidth().Pad(28).Gap(14), tok.RadiusCard)
							heroCard.Children(func() {
								v.Row().Gap(10).Items(v.Center).Children(func() {
									v.Image(BrandBitmap()).Size(34, 34).Radius(8)
									v.Column().Gap(2).Grow(1).Children(func() {
										v.Text("向当前书库提问，或直接生成结构化产出").FontSize(16).Bold().Color(tok.Text)
										scopeLine := "范围：" + bookLabelFn(st.SelectedBookID)
										if strings.TrimSpace(st.ScopeLabel) != "" {
											scopeLine = "专注范围：" + st.ScopeLabel + " · " + bookLabelFn(st.SelectedBookID)
										}
										v.Text(scopeLine).FontSize(12).Color(tok.TextMuted)
									})
								})
								v.Wrap("所有回答均基于原典检索与引文锚点，支持 Markdown 排版与结构化导出。").FontSize(13).Color(tok.TextMuted)
								v.Flow().Gap(6).Children(func() {
									for si, sp := range threadStarterPrompts {
										promptText := sp
										v.Key("starter:" + strconv.Itoa(si))
										chip := Interactive(tok, v.Row().Background(tok.CardAlt).Border(1, tok.BorderSub).Radius(10).PadX(10).PadY(6).Hit(v.ID(), promptText)).Hover(v.Look{}.Background(tok.Hover)).Children(func() {
											v.Text(promptText).FontSize(12).Color(tok.Text)
										})
										if chip.Clicked() {
											st.Input = promptText
										}
									}
								})
							})
						} else {
							turnOrdinal := 0
							for i, m := range st.Messages {
								msg := m
								if msg.Role == "user" {
									v.KeyInt(i)
									tb := v.Row().FillWidth().Children(func() {
										v.Spacer()
										v.Column().Background(tok.CardAlt).Border(1, tok.BorderSub).Radius(14).PadX(16).PadY(11).MaxWidth(560).Gap(5).Children(func() {
											if st.EditingMsgID == msg.ID {
												v.TextArea(&st.EditMsgText, "编辑提问", "修改提问内容...").Height(64).FillWidth()
												v.Row().Gap(6).Children(func() {
													v.Spacer()
													if v.Button("取消").XSmall().Ghost().Clicked() {
														st.EditingMsgID = ""
														st.EditMsgText = ""
													}
													if v.Button("保存并重跑").XSmall().Secondary().Disabled(strings.TrimSpace(st.EditMsgText) == "").Clicked() {
														edited := st.EditMsgText
														st.EditingMsgID = ""
														st.EditMsgText = ""
														if act.OnEditAndRerun != nil {
															act.OnEditAndRerun(msg.ID, edited)
														}
													}
												})
											} else {
												v.Wrap(msg.Text).FontSize(13.5).Color(tok.Text)
												if line := threadScopeSummaryLine(msg); line != "" {
													v.Text(line).FontSize(10.5).Color(tok.TextFaint).Ellipsis()
												}
												if !st.Busy {
													v.Row().Gap(4).Items(v.Center).Children(func() {
														v.Spacer()
														if act.OnEditAndRerun != nil {
															v.Key("msg-edit:" + orDefault(msg.ID, strconv.Itoa(i)))
															if v.Button("编辑重跑").Icon(IconEdit).XSmall().Ghost().Clicked() {
																st.EditingMsgID = msg.ID
																st.EditMsgText = msg.Text
															}
														}
														if act.OnDeleteTurn != nil {
															v.Key("msg-del:" + orDefault(msg.ID, strconv.Itoa(i)))
															if v.Button("删除本轮").Icon(IconTrash).XSmall().Ghost().Clicked() {
																act.OnDeleteTurn(msg.ID)
															}
														}
													})
												}
											}
										})
									})
									turnBoxes = append(turnBoxes, tb)
									turnOrdinal++
									continue
								}
								_ = turnOrdinal

								v.KeyInt(i)
								v.Column().Gap(10).FillWidth().Children(func() {
									v.Row().Gap(6).Items(v.Center).Children(func() {
										v.Image(BrandBitmap()).Size(16, 16).Radius(4)
										v.Text("Ardea").FontSize(12).Bold().Color(tok.TextMuted)
										if msg.Model != "" {
											Pill(TruncateLabel(msg.Model, 22), tok.CardAlt, tok.TextFaint)
										}
										v.Text("· " + msg.CreatedAt).FontSize(11).Color(tok.TextFaint)
										if line := threadScopeSummaryLine(msg); line != "" {
											v.Text(TruncateLabel("· "+line, 40)).FontSize(10.5).Color(tok.TextFaint).Shrink(1).Ellipsis()
										}
									})

									if len(msg.Trace) > 0 {
										msgKey := orDefault(msg.ID, strconv.Itoa(i))
										expanded := st.TraceExpanded[msgKey]
										arrow := "▸"
										if expanded {
											arrow = "▾"
										}
										v.Key("trace-toggle:" + msgKey)
										if v.Button(fmt.Sprintf("已查阅 %d 步 %s", len(msg.Trace), arrow)).XSmall().Ghost().Clicked() {
											if st.TraceExpanded == nil {
												st.TraceExpanded = map[string]bool{}
											}
											st.TraceExpanded[msgKey] = !expanded
										}
										if expanded {
											v.Column().Background(tok.CardAlt).Border(1, tok.Border).Radius(8).PadX(10).PadY(8).Gap(4).FillWidth().Children(func() {
												for ti, step := range msg.Trace {
													v.KeyInt(ti)
													mark := "✓"
													markColor := tok.Green
													detail := step.Summary
													if step.Error != "" {
														mark = "✗"
														markColor = tok.DangerFg
														detail = step.Error
													}
													v.Row().Gap(6).Items(v.Center).FillWidth().Children(func() {
														v.Text(mark).FontSize(11).Bold().Color(markColor)
														v.Text(agentToolLabel(step.Tool)).FontSize(11.5).Bold().Color(tok.TextMuted)
														if detail != "" {
															v.Text("· " + detail).FontSize(11).Color(tok.TextFaint).Shrink(1).Ellipsis()
														}
													})
												}
											})
										}
									}

									RenderMarkdownBlock(tok, st.mdState(orDefault(msg.ID, strconv.Itoa(i))), "回答正文 "+strconv.Itoa(i), msg.Text, MarkdownBlockOpts{
										OnClickCite: func(anchorID string) {
											if ref, ok := findMessageQueryRef(msg, anchorID); ok {
												st.ActiveCite = ref.QRefID
												if act.OnSelectQueryRef != nil {
													act.OnSelectQueryRef(ref)
												}
												return
											}
											st.ActiveCite = anchorID
											if act.OnSelectCite != nil {
												act.OnSelectCite(anchorID)
											}
										},
										OnClickWiki: act.OnOpenWikiLink,
									})

									if len(msg.Cites) > 0 || len(msg.QueryRefs) > 0 {
										v.Flow().Gap(6).Items(v.Center).Children(func() {
											for ci, cid := range msg.Cites {
												anchorID := cid
												active := st.ActiveCite == anchorID
												lbl := fmt.Sprintf("[引文 %d]", ci+1)
												if st.AnchorLabels != nil {
													if custom := strings.TrimSpace(st.AnchorLabels[anchorID]); custom != "" {
														lbl = custom
													}
												}
												if CiteChipLabeled(tok, "tcite:"+msg.ID+":"+anchorID+strconv.Itoa(ci), anchorID, lbl, active, anchorID) {
													st.ActiveCite = anchorID
													if act.OnSelectCite != nil {
														act.OnSelectCite(anchorID)
													}
												}
											}
											for qi, ref := range msg.QueryRefs {
												qref := ref
												active := st.ActiveCite == qref.QRefID
												lbl := threadQueryRefLabel(st.BookChoices, qref, qi)
												if CiteChipLabeled(tok, "tqref:"+msg.ID+":"+orDefault(qref.QRefID, "q")+strconv.Itoa(qi), qref.QRefID, lbl, active, qref.QRefID) {
													st.ActiveCite = qref.QRefID
													if act.OnSelectQueryRef != nil {
														act.OnSelectQueryRef(qref)
													}
												}
												if status := st.QueryRefStatus[qref.QRefID]; status != "" {
													label, bg, fg, _ := qrefStatusBadge(tok, status)
													Pill(label, bg, fg)
												}
											}
										})
									}

									if mx := st.SyntopicalByMsg[msg.ID]; mx != nil {
										renderThreadSyntopicalMatrix(tok, mx, act)
									}

									if msg.OutputID != "" {
										outID := msg.OutputID
										v.Row().Background(tok.Card).Border(1, tok.Border).Radius(10).PadX(14).PadY(10).Gap(10).Items(v.Center).Children(func() {
											Pill("产出已归档", tok.WarnBg, tok.WarnFg)
											v.Text(TruncateLabel(orDefault(st.Title, "结构化产出"), 30)).FontSize(13).Bold().Color(tok.Text).Grow(1)
											if v.Button("打开预览 →").Small().Outline().Clicked() && act.OnOpenOutput != nil {
												act.OnOpenOutput(outID)
											}
										})
									}

									if strings.TrimSpace(msg.PartialReason) != "" {
										v.Column().Background(tok.WarnBg).Border(1, tok.WarnFg).Radius(8).PadX(10).PadY(6).FillWidth().Children(func() {
											v.Wrap("核验提示：" + msg.PartialReason).FontSize(11.5).Color(tok.WarnFg)
										})
									}

									v.Row().Gap(6).Items(v.Center).Children(func() {
										footer := "已附原书引文"
										footerCol := tok.TextFaint
										if msg.Failed {
											footer = "调用失败"
											footerCol = tok.DangerFg
										} else if strings.TrimSpace(msg.PartialReason) != "" {
											footer = "未充分核验（存在缺口）"
										} else if len(msg.Cites) == 0 && len(msg.QueryRefs) == 0 {
											footer = "未附原典引文"
										}
										v.Text(footer).FontSize(11).Color(footerCol)
										v.Spacer()
										if strings.TrimSpace(msg.Text) != "" {
											v.Key("msg-copy:" + orDefault(msg.ID, strconv.Itoa(i)))
											if v.Button("复制").Icon(IconCopy).XSmall().Ghost().Tooltip("复制回答 Markdown（含原典引文）").Clicked() && act.OnCopyMessage != nil {
												act.OnCopyMessage(msg)
											}
										}
										if i == lastAssistantIdx && !st.Busy {
											v.Key("msg-regen:" + orDefault(msg.ID, strconv.Itoa(i)))
											if msg.Failed {
												if v.Button("重试").Icon(IconRefresh).XSmall().Outline().Clicked() && act.OnRegenerateLast != nil {
													act.OnRegenerateLast()
												}
											} else {
												if v.Button("重新生成").Icon(IconRefresh).XSmall().Ghost().Clicked() && act.OnRegenerateLast != nil {
													act.OnRegenerateLast()
												}
											}
										}
										if !msg.Failed {
											v.Key("msg-save:" + orDefault(msg.ID, strconv.Itoa(i)))
											if v.Button("保存为笔记").Icon(IconSparkles).Small().Outline().Clicked() && act.OnSaveToWiki != nil {
												act.OnSaveToWiki(msg)
											}
										}
									})
								})
							}
						}
						if len(st.OutOfScopeHints) > 0 {
							v.Column().Background(tok.WarnBg).Border(1, tok.WarnFg).Radius(10).PadX(14).PadY(10).Gap(4).Children(func() {
								v.Text("范围外另有命中").FontSize(12.5).Bold().Color(tok.WarnFg)
								for _, hint := range st.OutOfScopeHints {
									v.Wrap(hint).FontSize(11.5).Color(tok.WarnFg)
								}
							})
						}
						if st.Busy {
							v.Key("thread-streaming-turn")
							v.Column().Gap(10).FillWidth().Children(func() {
								v.Row().Gap(6).Items(v.Center).Children(func() {
									v.Image(BrandBitmap()).Size(16, 16).Radius(4)
									v.Text("Ardea").FontSize(12).Bold().Color(tok.TextMuted)
									if st.StreamingModel != "" {
										Pill(TruncateLabel(st.StreamingModel, 22), tok.CardAlt, tok.TextFaint)
									}
									statusText := "· 正在生成"
									if st.StreamingActiveTool != "" {
										statusText = "· 正在查证原典"
									}
									v.Text(statusText).FontSize(11).Color(tok.AccentText)
								})
								if len(st.StreamingTrace) > 0 || st.StreamingActiveTool != "" {
									v.Column().Background(tok.CardAlt).Border(1, tok.Border).Radius(8).PadX(10).PadY(8).Gap(4).FillWidth().Children(func() {
										for ti, step := range st.StreamingTrace {
											v.KeyInt(ti)
											mark := "✓"
											markColor := tok.Green
											detail := step.Summary
											if step.Error != "" {
												mark = "✗"
												markColor = tok.DangerFg
												detail = step.Error
											}
											v.Row().Gap(6).Items(v.Center).FillWidth().Children(func() {
												v.Text(mark).FontSize(11).Bold().Color(markColor)
												v.Text(agentToolLabel(step.Tool)).FontSize(11.5).Bold().Color(tok.TextMuted)
												if detail != "" {
													v.Text("· " + detail).FontSize(11).Color(tok.TextFaint).Shrink(1).Ellipsis()
												}
											})
										}
										if st.StreamingActiveTool != "" {
											v.Key("active-tool")
											v.Row().Gap(6).Items(v.Center).FillWidth().Children(func() {
												v.Text("⏳").FontSize(11).Color(tok.AccentText)
												v.Text("正在" + agentToolLabel(st.StreamingActiveTool) + "...").FontSize(11.5).Color(tok.AccentText).Shrink(1).Ellipsis()
											})
										}
									})
								}
								if strings.TrimSpace(st.StreamingText) != "" {
									RenderMarkdownBlock(tok, st.mdState("__streaming__"), "流式回答", st.StreamingText, MarkdownBlockOpts{
										OnClickWiki: act.OnOpenWikiLink,
									})
								} else {
									v.Row().Background(tok.AccentSoft).Border(1, tok.Border).Radius(10).PadX(14).PadY(10).Children(func() {
										v.Text(orDefault(st.BusyNote, "正在检索原典并综合研判...")).FontSize(12.5).Color(tok.AccentText)
									})
								}
							})
						}
					})
				})
			})

			topY := streamBox.Rect().Y
			for _, tb := range turnBoxes {
				y := tb.Rect().Y - topY
				if y < 0 {
					y = 0
				}
				newTurnY = append(newTurnY, y)
			}
			if len(newTurnY) == len(turns) {
				st.turnY = newTurnY
			}

			// Bottom centered Codex-style floating composer card.
			v.Column().FillWidth().Items(v.Center).PadX(28).PadY(12).Children(func() {
				v.Column().MaxWidth(760).FillWidth().Gap(8).Children(func() {
					if strings.TrimSpace(st.ScopeLabel) != "" {
						v.Key("thread-scope-banner")
						v.Flow().Gap(6).Items(v.Center).Children(func() {
							Pill("当前沿用书库筛选："+st.ScopeLabel, tok.AccentSoft, tok.AccentText)
							v.Text("命中不足时会提示范围外结果").FontSize(11).Color(tok.TextFaint).Grow(1)
							if act.OnClearFocusScope != nil {
								if v.Button("切换为全部藏书").XSmall().Ghost().Clicked() {
									act.OnClearFocusScope()
								}
							}
						})
					}
					if len(st.SelectedEvidence) > 0 {
						v.Key("thread-evidence-banner")
						v.Row().Gap(6).Items(v.Center).Children(func() {
							Pill(fmt.Sprintf("仅基于证据板提问 (%d 条)", len(st.SelectedEvidence)), tok.AccentSoft, tok.AccentText)
							v.Text("已限定证据片段，回答仅依据所选证据").FontSize(11).Color(tok.TextMuted).Grow(1).Ellipsis()
							if v.Button("清除证据限定").XSmall().Ghost().Clicked() && act.OnClearEvidence != nil {
								act.OnClearEvidence()
							}
						})
					}
					if st.Preflight != nil {
						renderThreadPreflight(tok, st.Preflight)
					}
					if st.ScopeOpen {
						renderThreadScopePicker(tok, st, act)
					}
					v.Key("thread-output-modes")
					v.Row().Gap(6).Children(func() {
						for _, om := range threadOutputModes {
							mode := om
							active := st.OutputMode == mode.Key
							bg, bd, fg := tok.CardAlt, tok.BorderSub, tok.TextMuted
							if active {
								bg, bd, fg = tok.AccentSoft, tok.Accent, tok.AccentText
							}
							v.Key("om:" + mode.Key)
							chip := Interactive(tok, v.Row().Background(bg).Border(1, bd).Radius(9).PadX(10).PadY(5).Hit(v.ID(), mode.Label)).Children(func() {
								t := v.Text(mode.Label).FontSize(11.5).Color(fg)
								if active {
									t.Weight(gfx.WeightSemibold)
								}
							})
							if chip.Clicked() {
								st.OutputMode = mode.Key
							}
						}
					})

					v.Key("thread-composer-box")
					composer := v.Column().Background(tok.Elevated).Border(1, tok.Border).Radius(18).PadX(16).PadY(12).Gap(8).Shadow(gfx.ShadowMD)
					composer = composer.Draw(func(d *v.DrawContext) {
						if d == nil || d.Rect.Width <= 4 {
							return
						}
						d.Canvas.Rounded(gfx.Rect{X: d.Rect.X + 14, Y: d.Rect.Y + 1, Width: d.Rect.Width - 28, Height: 1}, 0.5, tok.BorderSpec.WithAlpha(0.8))
					})
					composer.Children(func() {
						v.Key("thread-composer-input")
						v.TextArea(&st.Input, "对话输入框", fmt.Sprintf("向当前书库提问，或生成结构化产出（%s）...", outputModeLabel(st.OutputMode))).Height(58).FillWidth()
						scopeLbl := threadScopeButtonLabel(st, bookLabelFn)
						if strings.TrimSpace(st.Depth) == "" {
							st.Depth = "standard"
						}
						v.Flow().Gap(6).Items(v.Center).Children(func() {
							scopeBtn := v.Button(scopeLbl).XSmall()
							if st.ScopeOpen || threadScopeTotalCount(st) > 0 {
								scopeBtn = scopeBtn.Secondary()
							} else {
								scopeBtn = scopeBtn.Outline()
							}
							if scopeBtn.Clicked() {
								st.ScopeOpen = !st.ScopeOpen
							}
							if v.Select(&st.SelectedModel, modelIDs, modelLabelFn).Width(160).Changed() && act.OnModelChange != nil {
								act.OnModelChange(st.SelectedModel)
							}
							v.Spacer()
							if st.Busy && act.OnStop != nil {
								if v.Button("停止").Small().Outline().Clicked() {
									act.OnStop()
								}
							}
							sendClick := v.Button("发送").Icon(IconSend).Small().Primary().Tooltip("发送 (⌘↵ / Ctrl+Enter)").Disabled(st.Busy).Clicked()
							sendKey := v.Shortcut(v.Primary, "enter")
							if (sendClick || sendKey) && act.OnSend != nil && strings.TrimSpace(st.Input) != "" && !st.Busy {
								act.OnSend(st.Input, st.OutputMode, st.SelectedModel, st.SelectedBookID)
							}
						})
					})
				})
			})
		})
	})
}

func findMessageQueryRef(msg ThreadMessage, qrefID string) (QueryRef, bool) {
	qrefID = strings.TrimSpace(qrefID)
	if qrefID == "" {
		return QueryRef{}, false
	}
	for _, ref := range msg.QueryRefs {
		if ref.QRefID == qrefID {
			return ref, true
		}
	}
	return QueryRef{}, false
}

func syntopicalBadgeColors(tok Tokens, status string) (bg, fg gfx.Color) {
	switch status {
	case "support":
		return tok.DirectBg, tok.DirectFg
	case "conflict":
		return tok.DangerBg, tok.DangerFg
	case "conditional":
		return tok.WarnBg, tok.WarnFg
	case "incommensurable":
		return tok.SynthBg, tok.SynthFg
	default:
		return tok.GapBg, tok.GapFg
	}
}

func renderThreadSyntopicalMatrix(tok Tokens, mx *ThreadSyntopicalMatrix, act ThreadActions) {
	v.Column().Background(tok.Paper).Border(1, tok.BorderSub).Radius(14).Pad(16).Gap(10).FillWidth().Shadow(gfx.ShadowXS).Children(func() {
		v.Flow().Gap(8).Items(v.Center).Children(func() {
			Pill("跨书主题对比", tok.AccentSoft, tok.AccentText)
			Pill(fmt.Sprintf("%d 本书", mx.ScopeBookCount), tok.CardAlt, tok.TextMuted)
			v.Text("临时比较标尺（不改书库词表）").FontSize(11).Color(tok.TextFaint)
		})
		for ii, iss := range mx.Issues {
			v.Key("syn-iss:" + strconv.Itoa(ii))
			v.Column().Background(tok.Card).Border(1, tok.BorderSub).Radius(8).Pad(10).Gap(6).FillWidth().Children(func() {
				v.Text(iss.Issue).FontSize(13).Bold().Color(tok.Text)
				for ci, cell := range iss.Cells {
					v.Key("syn-cell:" + strconv.Itoa(ii) + ":" + strconv.Itoa(ci))
					bBg, bFg := syntopicalBadgeColors(tok, cell.Status)
					v.Row().Background(tok.CardAlt).Radius(6).PadX(10).PadY(7).Gap(8).Items(v.Start).FillWidth().Children(func() {
						v.Text(TruncateLabel(orDefault(cell.BookTitle, cell.WorkID), 18)).FontSize(12).Bold().Color(tok.Text).Width(130).Shrink(0)
						v.Column().Gap(3).Grow(1).Children(func() {
							Pill(orDefault(cell.Label, cell.Status), bBg, bFg)
							if strings.TrimSpace(cell.Reason) != "" && cell.Reason != cell.Label {
								v.Wrap(TruncateLabel(cell.Reason, 120)).FontSize(11).Color(tok.TextMuted)
							}
							if len(cell.AnchorIDs) > 0 {
								v.Flow().Gap(4).Children(func() {
									for ai, aid := range cell.AnchorIDs {
										if ai >= 3 {
											break
										}
										id := aid
										if CiteChipLabeled(tok, fmt.Sprintf("syn-a:%d:%d:%s", ii, ci, id), id, fmt.Sprintf("引文 %d", ai+1), false, id) && act.OnSelectCite != nil {
											act.OnSelectCite(id)
										}
									}
								})
							}
						})
					})
				}
			})
		}
	})
}

func threadScopeSummaryLine(msg ThreadMessage) string {
	if s := strings.TrimSpace(msg.ScopeSummary); s != "" {
		return "范围：" + s
	}
	if len(msg.ScopeBookIDs) > 0 {
		return "范围书目：" + strings.Join(msg.ScopeBookIDs, "、")
	}
	return ""
}

func threadQueryRefLabel(books []BookChoice, ref QueryRef, idx int) string {
	for _, b := range books {
		if b.ID != "" && b.ID == ref.BookID && strings.TrimSpace(b.Title) != "" {
			return TruncateLabel(b.Title, 14)
		}
	}
	return fmt.Sprintf("证据 %d", idx+1)
}

func threadScopeTotalCount(st *ThreadViewState) int {
	n := threadScopeCount(st)
	if strings.TrimSpace(st.SelectedBookID) != "" && !containsString(st.Scope.BookIDs, st.SelectedBookID) {
		n++
	}
	return n
}

func threadScopeButtonLabel(st *ThreadViewState, bookLabelFn func(string) string) string {
	n := threadScopeTotalCount(st)
	if n == 0 {
		return "提问范围"
	}
	if n == 1 && strings.TrimSpace(st.SelectedBookID) != "" && threadScopeCount(st) == 0 {
		return "提问范围：" + TruncateLabel(bookLabelFn(st.SelectedBookID), 10)
	}
	return fmt.Sprintf("提问范围 (%d)", n)
}

func threadScopeCount(st *ThreadViewState) int {
	return len(st.Scope.BookIDs) + len(st.Scope.TagsAny) + len(st.Scope.TagsAll) + len(st.Scope.ExcludeTags) + len(st.Scope.Profiles) + len(st.ScopeShelfIDs)
}

func threadScopeSelectionSummary(st *ThreadViewState) string {
	if threadScopeCount(st) == 0 {
		return "可叠加书籍 / 标签 / 书架"
	}
	return fmt.Sprintf("已选：书籍 %d · 标签 %d · 体裁 %d · 书架 %d",
		len(st.Scope.BookIDs), len(st.Scope.TagsAny), len(st.Scope.Profiles), len(st.ScopeShelfIDs))
}

func containsString(list []string, target string) bool {
	for _, v := range list {
		if v == target {
			return true
		}
	}
	return false
}

func toggleString(list []string, target string) []string {
	for i, v := range list {
		if v == target {
			out := append([]string(nil), list[:i]...)
			return append(out, list[i+1:]...)
		}
	}
	return append(append([]string(nil), list...), target)
}

func scopeChip(tok Tokens, key, label string, active bool) bool {
	bg, bd, fg := tok.Bg, tok.BorderSub, tok.TextMuted
	if active {
		bg, bd, fg = tok.AccentSoft, tok.Accent, tok.AccentText
	}
	v.Key(key)
	chip := v.Row().Background(bg).Border(1, bd).Radius(6).PadX(8).PadY(4).Items(v.Center).Hit(v.ID(), label).Children(func() {
		t := v.Text(label).FontSize(11).Color(fg)
		if active {
			t.Bold()
		}
	})
	return chip.Clicked()
}

func renderThreadScopePicker(tok Tokens, st *ThreadViewState, act ThreadActions) {
	onChanged := act.OnScopeChanged
	v.Key("thread-scope-picker")
	v.Column().Background(tok.Card).Border(1, tok.Border).Radius(10).PadX(12).PadY(10).Gap(8).Children(func() {
		v.Row().Gap(6).Items(v.Center).Children(func() {
			v.Text("提问范围（可叠加筛选）").FontSize(11.5).Bold().Color(tok.TextMuted).Grow(1)
			if threadScopeTotalCount(st) > 0 {
				if v.Button("全部藏书").XSmall().Ghost().Clicked() {
					st.SelectedBookID = ""
					st.Scope = model.Scope{}
					st.ScopeShelfIDs = nil
					if onChanged != nil {
						onChanged()
					}
				}
			}
			if v.Button("收起").XSmall().Ghost().Clicked() {
				st.ScopeOpen = false
			}
		})
		hasBooks := false
		for _, bc := range st.BookChoices {
			if strings.TrimSpace(bc.ID) != "" {
				hasBooks = true
				break
			}
		}
		if hasBooks {
			v.Column().Gap(3).Children(func() {
				v.Text("书籍").FontSize(10.5).Bold().Color(tok.TextFaint)
				v.Flow().Gap(4).Children(func() {
					for _, bc := range st.BookChoices {
						choice := bc
						if strings.TrimSpace(choice.ID) == "" {
							continue
						}
						active := containsString(st.Scope.BookIDs, choice.ID)
						if scopeChip(tok, "scope-book:"+choice.ID, TruncateLabel(choice.Title, 16), active) {
							st.Scope.BookIDs = toggleString(st.Scope.BookIDs, choice.ID)
							if onChanged != nil {
								onChanged()
							}
						}
					}
				})
			})
		}
		if len(st.TagChoices) > 0 {
			v.Column().Gap(3).Children(func() {
				v.Text("标签").FontSize(10.5).Bold().Color(tok.TextFaint)
				v.Flow().Gap(4).Children(func() {
					for _, tag := range st.TagChoices {
						tg := tag
						active := containsString(st.Scope.TagsAny, tg)
						if scopeChip(tok, "scope-tag:"+tg, TruncateLabel(tg, 16), active) {
							st.Scope.TagsAny = toggleString(st.Scope.TagsAny, tg)
							if onChanged != nil {
								onChanged()
							}
						}
					}
				})
			})
		}
		if len(st.ProfileChoices) > 0 {
			v.Column().Gap(3).Children(func() {
				v.Text("书籍体裁").FontSize(10.5).Bold().Color(tok.TextFaint)
				v.Flow().Gap(4).Children(func() {
					for _, profile := range st.ProfileChoices {
						pf := profile
						active := containsString(st.Scope.Profiles, pf)
						if scopeChip(tok, "scope-profile:"+pf, TruncateLabel(libraryProfileLabel(pf), 16), active) {
							st.Scope.Profiles = toggleString(st.Scope.Profiles, pf)
							if onChanged != nil {
								onChanged()
							}
						}
					}
				})
			})
		}
		if len(st.ShelfChoices) > 0 {
			v.Column().Gap(3).Children(func() {
				v.Text("书架").FontSize(10.5).Bold().Color(tok.TextFaint)
				v.Flow().Gap(4).Children(func() {
					for _, sh := range st.ShelfChoices {
						shelf := sh
						if strings.TrimSpace(shelf.ID) == "" {
							continue
						}
						active := containsString(st.ScopeShelfIDs, shelf.ID)
						if scopeChip(tok, "scope-shelf:"+shelf.ID, TruncateLabel(orDefault(shelf.Name, shelf.ID), 16), active) {
							st.ScopeShelfIDs = toggleString(st.ScopeShelfIDs, shelf.ID)
							if onChanged != nil {
								onChanged()
							}
						}
					}
				})
			})
		}
		if !hasBooks && len(st.TagChoices) == 0 && len(st.ProfileChoices) == 0 && len(st.ShelfChoices) == 0 {
			v.Text("当前书库尚未设置标签或书架。").FontSize(11).Color(tok.TextMuted)
		}
		v.Row().Height(1).FillWidth().Background(tok.BorderSub)
		v.Flow().Gap(6).Items(v.Center).Children(func() {
			v.Text("检索深度").FontSize(11).Color(tok.TextMuted)
			if v.Select(&st.Depth, threadDepthOptions, threadDepthLabel).Width(104).Changed() && act.OnDepthChange != nil {
				act.OnDepthChange(st.Depth)
			}
			v.Spacer()
			if act.OnPreflight != nil {
				if v.Button("范围预检").XSmall().Outline().Clicked() {
					act.OnPreflight()
				}
			}
		})
	})
}

func renderThreadPreflight(tok Tokens, pf *PreflightInfo) {
	if pf == nil {
		return
	}
	v.Key("thread-preflight")
	v.Column().Background(tok.CardAlt).Border(1, tok.BorderSub).Radius(8).PadX(10).PadY(7).Gap(4).Children(func() {
		v.Row().Gap(6).Items(v.Center).Children(func() {
			v.Text(fmt.Sprintf("本地预检 · 命中 %d 条", pf.TotalHits)).FontSize(11.5).Bold().Color(tok.Text)
			if pf.OutOfScopeCount > 0 {
				Pill(fmt.Sprintf("范围外命中 %d 条", pf.OutOfScopeCount), tok.WarnBg, tok.WarnFg)
			}
			v.Spacer()
			if strings.TrimSpace(pf.CrossDomainWarning) != "" {
				Pill("跨领域命中", tok.WarnBg, tok.WarnFg)
			}
		})
		if len(pf.TagCounts) > 0 {
			tags := make([]string, 0, len(pf.TagCounts))
			for k := range pf.TagCounts {
				tags = append(tags, k)
			}
			sort.Strings(tags)
			v.Flow().Gap(4).Children(func() {
				for _, tg := range tags {
					v.Key("preflight-tag:" + tg)
					Pill(fmt.Sprintf("%s: %d", tg, pf.TagCounts[tg]), tok.AccentSoft, tok.AccentText)
				}
			})
		}
		if strings.TrimSpace(pf.CrossDomainWarning) != "" {
			v.Wrap(pf.CrossDomainWarning).FontSize(11.5).Color(tok.WarnFg)
		}
	})
}

func modelSelectArgs(opts []ModelChoice, current *string) ([]string, func(string) string) {
	ids := make([]string, 0, len(opts)+1)
	labels := make(map[string]string, len(opts)+1)
	for _, o := range opts {
		if _, exists := labels[o.ID]; !exists {
			ids = append(ids, o.ID)
			labels[o.ID] = o.Label
		}
	}
	if _, exists := labels[*current]; !exists {
		ids = append(ids, *current)
		labels[*current] = *current
	}
	return ids, func(id string) string {
		if l, ok := labels[id]; ok {
			return l
		}
		return id
	}
}

func bookSelectArgs(opts []BookChoice, current *string) ([]string, func(string) string) {
	ids := make([]string, 0, len(opts)+1)
	labels := make(map[string]string, len(opts)+1)
	for _, o := range opts {
		if _, exists := labels[o.ID]; !exists {
			ids = append(ids, o.ID)
			labels[o.ID] = o.Title
		}
	}
	if _, exists := labels[*current]; !exists {
		ids = append(ids, *current)
		labels[*current] = "全部书目"
	}
	return ids, func(id string) string {
		if l, ok := labels[id]; ok {
			return l
		}
		return "全部书目"
	}
}

func outputModeLabel(mode string) string {
	for _, om := range threadOutputModes {
		if om.Key == mode {
			return om.Label
		}
	}
	return "原典问答"
}

func agentToolLabel(tool string) string {
	switch tool {
	case "list_books":
		return "浏览书库目录"
	case "search_passages":
		return "检索原典段落"
	case "read_section":
		return "精读章节正文"
	case "get_attribution_window":
		return "核验引文上下文"
	case "read_wiki":
		return "查阅知识笔记"
	case "list_claims":
		return "查阅结构化命题"
	default:
		return tool
	}
}
