package views

import (
	"fmt"
	"strings"

	v "github.com/vivaui/viva/ui"
)

// ThreadViewState holds state for the Codex-style Q&A Thread workspace.
type ThreadViewState struct {
	ThreadID   string
	Title      string
	BookNames  []string
	Messages   []ThreadMessage
	Input      string
	OutputMode string // "chat" | "md" | "ppt" | "outline"
	Busy       bool
	BusyNote   string
	ActiveCite string
}

// ThreadActions wires Q&A Thread interactions to the app controller.
type ThreadActions struct {
	OnSend       func(prompt, outputMode string)
	OnNewThread  func()
	OnSelectCite func(anchorID string)
	OnOpenOutput func(outputID string)
	OnSaveToWiki func(msg ThreadMessage)
}

var threadOutputModes = []struct {
	Key   string
	Label string
}{
	{"md", "生成 MD 报告"},
	{"ppt", "制作 PPT 幻灯片"},
	{"outline", "整理对比大纲"},
}

// RenderThread renders the Codex-style Q&A conversation stream matching ardea-workbench-b.html.
func RenderThread(c v.C, tok Tokens, st *ThreadViewState, act ThreadActions) {
	if st.OutputMode == "" {
		st.OutputMode = "chat"
	}
	scopeText := "全部书目"
	if len(st.BookNames) > 0 {
		scopeText = strings.Join(st.BookNames, " · ")
	}

	v.Column(c).Background(tok.Bg).Grow(1).FillHeight().Children(func() {
		v.Scroll(c).Grow(1).Children(func() {
			v.Column(c).PadX(32).PadY(24).Gap(16).MaxWidth(760).Children(func() {
				if len(st.Messages) == 0 {
					v.Column(c).Background(tok.CardAlt).Border(1, tok.Border).Radius(10).Pad(22).Gap(8).Children(func() {
						v.Text(c, "向当前书库提问，或直接生成结构化产出").FontSize(15).Bold().Color(tok.Text)
						v.Wrap(c, "所有回答均基于原典检索与引文锚点；点击下方快捷产出按钮可生成 Markdown 报告、PPT 幻灯片或对比大纲。").FontSize(12.5).Color(tok.TextMuted)
					})
				} else {
					for i, m := range st.Messages {
						msg := m
						if msg.Role == "user" {
							v.Row(c.KeyInt(i)).Children(func() {
								v.Spacer(c)
								v.Column(c).Background(tok.CardAlt).Radius(12).PadX(16).PadY(11).MaxWidth(540).Children(func() {
									v.Wrap(c, msg.Text).FontSize(13.5).Color(tok.Text)
								})
							})
							continue
						}

						v.Column(c.KeyInt(i)).Gap(10).Children(func() {
							v.Wrap(c, msg.Text).FontSize(13.5).Color(tok.Text)

							if len(msg.Cites) > 0 {
								v.Flow(c).Gap(6).Children(func() {
									for ci, cid := range msg.Cites {
										anchorID := cid
										active := st.ActiveCite == anchorID
										cBg, cFg, cBd := tok.CardAlt, tok.AccentText, tok.Border
										if active {
											cBg, cFg, cBd = tok.WarnBg, tok.WarnFg, tok.WarnFg
										}
										cCtx := c.Key("tcite:" + msg.ID + ":" + anchorID + fmtInt(ci))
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

							if msg.OutputID != "" {
								outID := msg.OutputID
								v.Row(c).Background(tok.Card).Border(1, tok.Border).Radius(10).PadX(14).PadY(10).Gap(10).Items(v.Center).Children(func() {
									Pill(c, "产出已归档", tok.WarnBg, tok.WarnFg)
									v.Text(c, TruncateLabel(orDefault(st.Title, "结构化产出"), 30)).FontSize(13).Bold().Color(tok.Text).Grow(1)
									if v.Button(c, "打开预览 →").Small().Outline().Clicked() && act.OnOpenOutput != nil {
										act.OnOpenOutput(outID)
									}
								})
							}

							v.Row(c).Items(v.Center).Children(func() {
								v.Text(c, "已锚定原典引文 · "+msg.CreatedAt).FontSize(11).Color(tok.TextFaint)
								v.Spacer(c)
								if v.Button(c, "沉淀为专题 Wiki").Icon(IconSparkles).Small().Outline().Clicked() && act.OnSaveToWiki != nil {
									act.OnSaveToWiki(msg)
								}
							})
						})
					}
				}
				if st.Busy {
					v.Row(c).Background(tok.AccentSoft).Radius(8).PadX(14).PadY(10).Children(func() {
						v.Text(c, orDefault(st.BusyNote, "正在检索原典并综合研判...")).FontSize(12).Color(tok.AccentText)
					})
				}
			})
		})

		// Bottom floating quick-output chips + unified rounded composer card.
		v.Column(c).PadX(32).PadY(14).Gap(8).MaxWidth(760).Children(func() {
			v.Row(c).Gap(6).Children(func() {
				for _, om := range threadOutputModes {
					mode := om
					active := st.OutputMode == mode.Key
					bg, bd, fg := tok.Card, tok.Border, tok.Text
					if active {
						bg, bd, fg = tok.AccentSoft, tok.Accent, tok.AccentText
					}
					mCtx := c.Key("om:" + mode.Key)
					chip := v.Row(mCtx).Background(bg).Border(1, bd).Radius(7).PadX(10).PadY(5).Hit(v.ID(mCtx), mode.Label).Children(func() {
						v.Text(c, mode.Label).FontSize(11.5).Bold().Color(fg)
					})
					if chip.Clicked() {
						if st.OutputMode == mode.Key {
							st.OutputMode = "chat"
						} else {
							st.OutputMode = mode.Key
						}
					}
				}
			})

			v.Column(c).Background(tok.Card).Border(1, tok.Border).Radius(12).PadX(14).PadY(10).Gap(8).Children(func() {
				v.TextField(c, &st.Input, "", fmt.Sprintf("向当前书库提问，或指令生成 MD / PPT（模式：%s）...", outputModeLabel(st.OutputMode)))
				v.Row(c).Items(v.Center).Children(func() {
					v.Row(c).Background(tok.CardAlt).Radius(6).PadX(8).PadY(4).Children(func() {
						v.Text(c, TruncateLabel(scopeText, 24)).FontSize(11.5).Color(tok.TextMuted)
					})
					v.Spacer(c)
					if v.Button(c, "发送").Icon(IconSend).Small().Disabled(st.Busy).Clicked() && act.OnSend != nil && strings.TrimSpace(st.Input) != "" && !st.Busy {
						act.OnSend(st.Input, st.OutputMode)
					}
				})
			})
		})
	})
}

func outputModeLabel(mode string) string {
	for _, om := range threadOutputModes {
		if om.Key == mode {
			return om.Label
		}
	}
	return "普通问答"
}
