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
	{"chat", "普通问答"},
	{"md", "生成 MD"},
	{"ppt", "生成 PPT"},
	{"outline", "对比大纲"},
}

// RenderThread renders the Q&A conversation stream and output-aware composer.
func RenderThread(c v.C, tok Tokens, st *ThreadViewState, act ThreadActions) {
	if st.OutputMode == "" {
		st.OutputMode = "chat"
	}
	scopeText := "全部藏书"
	if len(st.BookNames) > 0 {
		scopeText = strings.Join(st.BookNames, " · ")
	}

	v.Column(c).Gap(10).Pad(16).Grow(1).Children(func() {
		v.Row(c).Items(v.Center).Children(func() {
			v.Column(c).Gap(2).Grow(1).Children(func() {
				v.Text(c, TruncateLabel(orDefault(st.Title, "新对话"), 42)).FontSize(16).Bold().Color(tok.Text)
				v.Text(c, "检索范围："+TruncateLabel(scopeText, 56)).FontSize(11).Color(tok.TextMuted)
			})
			if v.Button(c, "+ 新对话").Small().Secondary().Clicked() && act.OnNewThread != nil {
				act.OnNewThread()
			}
		})

		v.Divider(c)

		v.Scroll(c).Grow(1).Children(func() {
			v.Column(c).Gap(10).Children(func() {
				if len(st.Messages) == 0 {
					v.Column(c).Background(tok.Surface).Border(1, tok.BorderSub).Radius(tok.Radius).PadX(20).PadY(18).Gap(8).Children(func() {
						v.Text(c, "向当前书库提问，或直接生成结构化产出").FontSize(15).Bold().Color(tok.Text)
						v.Wrap(c, "所有回答均基于原典检索与引文锚点；你也可以在下方选择「生成 MD」「生成 PPT」或「对比大纲」，生成后可在「产出」工作台查看与导出。").FontSize(12).Color(tok.TextMuted)
					})
				} else {
					for i, m := range st.Messages {
						msg := m
						if msg.Role == "user" {
							v.Row(c.KeyInt(i)).Children(func() {
								v.Spacer(c)
								v.Column(c).Background(tok.CardAlt).Border(1, tok.BorderSub).Radius(tok.Radius).PadX(14).PadY(10).Gap(4).MaxWidth(640).Children(func() {
									v.Text(c, "你 · "+msg.CreatedAt).FontSize(10).Color(tok.TextFaint)
									v.Wrap(c, msg.Text).FontSize(13).Color(tok.Text)
								})
							})
							continue
						}
						v.Column(c.KeyInt(i)).Background(tok.Card).Border(1, tok.BorderSub).Radius(tok.Radius).PadX(16).PadY(14).Gap(8).Children(func() {
							v.Row(c).Items(v.Center).Children(func() {
								Pill(c, "Ardea 综合研判", tok.AccentSoft, tok.AccentText)
								v.Spacer(c)
								v.Text(c, msg.CreatedAt).FontSize(10).Color(tok.TextFaint)
							})
							v.Wrap(c, msg.Text).FontSize(13).Color(tok.Text)
							if len(msg.Cites) > 0 {
								v.Flow(c).Gap(6).Children(func() {
									for ci, cid := range msg.Cites {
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
							v.Row(c).Gap(8).Children(func() {
								if msg.OutputID != "" && v.Button(c, "在「产出」中查看").Small().Clicked() && act.OnOpenOutput != nil {
									act.OnOpenOutput(msg.OutputID)
								}
								if v.Button(c, "沉淀为专题 Wiki").Small().Ghost().Clicked() && act.OnSaveToWiki != nil {
									act.OnSaveToWiki(msg)
								}
							})
						})
					}
				}
				if st.Busy {
					v.Column(c).Background(tok.AccentSoft).Radius(tok.Radius).PadX(14).PadY(10).Children(func() {
						v.Text(c, orDefault(st.BusyNote, "正在检索原典并综合研判...")).FontSize(12).Color(tok.AccentText)
					})
				}
			})
		})

		v.Column(c).Background(tok.Surface).Border(1, tok.Border).Radius(tok.Radius).PadX(12).PadY(10).Gap(8).Children(func() {
			v.Row(c).Gap(6).Children(func() {
				for _, om := range threadOutputModes {
					mode := om
					if modeBtn(c, mode.Label, st.OutputMode == mode.Key) {
						st.OutputMode = mode.Key
					}
				}
			})
			v.Row(c).Gap(8).Items(v.Center).Children(func() {
				v.TextField(c, &st.Input, "", fmt.Sprintf("向当前书库提问（模式：%s）...", outputModeLabel(st.OutputMode))).Grow(1)
				if v.Button(c, "发送").Disabled(st.Busy).Clicked() && act.OnSend != nil && strings.TrimSpace(st.Input) != "" && !st.Busy {
					act.OnSend(st.Input, st.OutputMode)
				}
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
