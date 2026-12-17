package views

import (
	"fmt"

	v "github.com/vivaui/viva/ui"
)

// OnboardingState holds state for the 3-step first-run onboarding flow.
type OnboardingState struct {
	Step       int // 1, 2, 3
	LibraryDir string
	HasBooks   bool
	HasModels  bool
}

// OnboardingActions wires onboarding step actions to the app controller.
type OnboardingActions struct {
	OnSelectDir    func()
	OnImportMagpie func()
	OnOpenSettings func()
	OnImportBook   func()
	OnFinish       func()
}

// RenderOnboarding renders the 3-step guided setup flow.
func RenderOnboarding(c v.C, tok Tokens, st *OnboardingState, act OnboardingActions) {
	if st.Step < 1 || st.Step > 3 {
		st.Step = 1
	}

	steps := []struct {
		Num   int
		Title string
	}{
		{1, "准备个人书库"},
		{2, "连接推理与向量模型"},
		{3, "导入首本电子书"},
	}

	v.Column(c).Gap(14).Pad(20).Grow(1).Children(func() {
		v.Row(c).Items(v.Center).Children(func() {
			v.Column(c).Gap(4).Grow(1).Children(func() {
				v.Text(c, "欢迎使用 Ardea 个人知识工作台").FontSize(20).Bold().Color(tok.Text)
				v.Text(c, "三步完成书库初始化与原典溯源环境配置").FontSize(13).Color(tok.TextMuted)
			})
			if v.Button(c, "跳过引导").Ghost().Clicked() && act.OnFinish != nil {
				act.OnFinish()
			}
		})

		v.Row(c).Gap(10).Children(func() {
			for i, s := range steps {
				item := s
				bg, fg := tok.CardAlt, tok.TextMuted
				if st.Step == item.Num {
					bg, fg = tok.AccentSoft, tok.AccentText
				} else if st.Step > item.Num {
					bg, fg = tok.GreenSoft, tok.Green
				}
				pillCtx := c.KeyInt(i)
				pill := v.Row(pillCtx).Background(tok.Card).Border(1, tok.BorderSub).Radius(tok.Radius).PadX(12).PadY(8).Gap(6).Items(v.Center).Hit(v.ID(pillCtx), item.Title).Children(func() {
					Pill(c, fmt.Sprintf("Step %d", item.Num), bg, fg)
					v.Text(c, item.Title).FontSize(12).Bold().Color(tok.Text)
				})
				if pill.Clicked() {
					st.Step = item.Num
				}
			}
		})

		v.Column(c).Background(tok.Card).Border(1, tok.BorderSub).Radius(tok.Radius).PadX(24).PadY(22).Gap(12).Grow(1).Children(func() {
			switch st.Step {
			case 1:
				v.Text(c, "1. 选择个人书库目录").FontSize(16).Bold().Color(tok.Text)
				v.Wrap(c, "Ardea 所有藏书、Wiki 页面、原文锚点与产出文档都保存在你本地的书库目录中。").FontSize(13).Color(tok.TextMuted)
				v.Row(c).Background(tok.CardAlt).Radius(6).PadX(12).PadY(10).Children(func() {
					v.Text(c, "当前目录："+orDefault(st.LibraryDir, "尚未选择")).FontSize(12).Color(tok.Text)
				})
				v.Row(c).Gap(8).Children(func() {
					if v.Button(c, "选择书库目录...").Clicked() && act.OnSelectDir != nil {
						act.OnSelectDir()
					}
					if v.Button(c, "下一步 →").Secondary().Clicked() {
						st.Step = 2
					}
				})
			case 2:
				status := "尚未检测到完整模型配置"
				if st.HasModels {
					status = "已检测到可用 Chat + Embedding 模型"
				}
				v.Text(c, "2. 连接大模型与 Embedding").FontSize(16).Bold().Color(tok.Text)
				v.Text(c, "状态："+status).FontSize(13).Color(tok.TextMuted)
				v.Row(c).Gap(8).Children(func() {
					if v.Button(c, "一键导入 Magpie 配置").Clicked() && act.OnImportMagpie != nil {
						act.OnImportMagpie()
					}
					if v.Button(c, "前往设置手动填写").Secondary().Clicked() && act.OnOpenSettings != nil {
						act.OnOpenSettings()
					}
					if v.Button(c, "下一步 →").Ghost().Clicked() {
						st.Step = 3
					}
				})
			default:
				v.Text(c, "3. 导入你的第一本书").FontSize(16).Bold().Color(tok.Text)
				v.Wrap(c, "支持 EPUB、PDF 与 Markdown。导入后即可在「问答」提问、「Wiki」浏览或生成「产出」。").FontSize(13).Color(tok.TextMuted)
				v.Row(c).Gap(8).Children(func() {
					if v.Button(c, "导入电子书...").Clicked() && act.OnImportBook != nil {
						act.OnImportBook()
					}
					if v.Button(c, "进入工作台").Secondary().Clicked() && act.OnFinish != nil {
						act.OnFinish()
					}
				})
			}
		})
	})
}
