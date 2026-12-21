package views

import (
	"fmt"
	"strconv"
	"strings"

	v "github.com/vivaui/viva/ui"
)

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

// ThreadViewState holds state for the Codex-style Q&A Thread workspace.
type ThreadViewState struct {
	ThreadID        string
	Title           string
	BookNames       []string
	Messages        []ThreadMessage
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

	ActiveTurnIdx     int
	pendingScrollTurn int
	hasPendingScroll  bool
	turnY             []float32
	mdBlocks          map[string]*MarkdownBlockState
}

// ThreadActions wires Q&A Thread interactions to the app controller.
type ThreadActions struct {
	OnSend         func(prompt, outputMode, model, bookID string)
	OnNewThread    func()
	OnSelectCite   func(anchorID string)
	OnOpenWikiLink func(slug string)
	OnOpenOutput   func(outputID string)
	OnSaveToWiki   func(msg ThreadMessage)
}

var threadOutputModes = []struct {
	Key   string
	Label string
}{
	{"chat", "原典问答"},
	{"md", "生成 MD 报告"},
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
	bookIDs, bookLabelFn := bookSelectArgs(st.BookChoices, &st.SelectedBookID)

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
		v.Column().Background(tok.Bg).Grow(1).FillHeight().Children(func() {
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
							v.Column().Background(tok.Surface).Border(1, tok.Border).Radius(14).Pad(26).Gap(12).Children(func() {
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
										chip := v.Row().Background(tok.CardAlt).Border(1, tok.BorderSub).Radius(8).PadX(10).PadY(6).Hit(v.ID(), promptText).Children(func() {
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
										v.Column().Background(tok.CardAlt).Border(1, tok.BorderSub).Radius(14).PadX(16).PadY(11).MaxWidth(560).Children(func() {
											v.Wrap(msg.Text).FontSize(13.5).Color(tok.Text)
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
									})

									RenderMarkdownBlock(tok, st.mdState(orDefault(msg.ID, strconv.Itoa(i))), "回答正文 "+strconv.Itoa(i), msg.Text, MarkdownBlockOpts{
										OnClickCite: func(anchorID string) {
											st.ActiveCite = anchorID
											if act.OnSelectCite != nil {
												act.OnSelectCite(anchorID)
											}
										},
										OnClickWiki: act.OnOpenWikiLink,
									})

									if len(msg.Cites) > 0 {
										v.Flow().Gap(6).Children(func() {
											for ci, cid := range msg.Cites {
												anchorID := cid
												active := st.ActiveCite == anchorID
												if CiteChip(tok, "tcite:"+msg.ID+":"+anchorID+strconv.Itoa(ci), anchorID, active) {
													st.ActiveCite = anchorID
													if act.OnSelectCite != nil {
														act.OnSelectCite(anchorID)
													}
												}
											}
										})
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

									v.Row().Items(v.Center).Children(func() {
										v.Text("已锚定原典引文").FontSize(11).Color(tok.TextFaint)
										v.Spacer()
										if v.Button("沉淀为专题 Wiki").Icon(IconSparkles).Small().Outline().Clicked() && act.OnSaveToWiki != nil {
											act.OnSaveToWiki(msg)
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
							v.Row().Background(tok.AccentSoft).Border(1, tok.Border).Radius(10).PadX(14).PadY(10).Children(func() {
								v.Text(orDefault(st.BusyNote, "正在检索原典并综合研判...")).FontSize(12.5).Color(tok.AccentText)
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
						v.Row().Gap(6).Items(v.Center).Children(func() {
							Pill("专注范围："+st.ScopeLabel, tok.AccentSoft, tok.AccentText)
							v.Text("问答复用书库专注范围，命中不足时提示范围外结果").FontSize(11).Color(tok.TextFaint).Grow(1).Ellipsis()
						})
					}
					v.Row().Gap(6).Children(func() {
						for _, om := range threadOutputModes {
							mode := om
							active := st.OutputMode == mode.Key
							bg, bd, fg := tok.Card, tok.Border, tok.TextMuted
							if active {
								bg, bd, fg = tok.AccentSoft, tok.Accent, tok.AccentText
							}
							v.Key("om:" + mode.Key)
							chip := v.Row().Background(bg).Border(1, bd).Radius(7).PadX(10).PadY(5).Hit(v.ID(), mode.Label).Children(func() {
								t := v.Text(mode.Label).FontSize(11.5).Color(fg)
								if active {
									t.Bold()
								}
							})
							if chip.Clicked() {
								st.OutputMode = mode.Key
							}
						}
					})

					v.Column().Background(tok.Card).Border(1, tok.Border).Radius(16).PadX(14).PadY(10).Gap(8).Children(func() {
						v.TextArea(&st.Input, "对话输入框", fmt.Sprintf("向当前书库提问，或生成结构化产出（%s）...", outputModeLabel(st.OutputMode))).Height(58).FillWidth()
						v.Row().Gap(8).Items(v.Center).Children(func() {
							v.Select(&st.SelectedModel, modelIDs, modelLabelFn).Width(172)
							v.Select(&st.SelectedBookID, bookIDs, bookLabelFn).Width(156)
							v.Spacer()
							sendClick := v.Button("发送").Icon(IconSend).Small().Disabled(st.Busy).Clicked()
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
