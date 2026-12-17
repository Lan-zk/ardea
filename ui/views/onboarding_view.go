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

// RenderOnboarding renders the centered 3-step guided setup flow matching ardea-workbench-b.html.
func RenderOnboarding(c v.C, tok Tokens, st *OnboardingState, act OnboardingActions) {
	if st.Step < 1 || st.Step > 3 {
		st.Step = 1
	}

	v.Column(c).Background(tok.Bg).Grow(1).Fill().Justify(v.Center).Items(v.Center).Pad(24).Children(func() {
		v.Column(c).Width(620).Gap(16).Children(func() {
			v.Row(c).Items(v.Center).Children(func() {
				v.Text(c, "欢迎使用 Ardea").FontSize(22).Bold().Color(tok.Text).Grow(1)
				v.Row(c).Background(tok.CardAlt).Radius(8).Pad(3).Gap(2).Children(func() {
					for i := 1; i <= 3; i++ {
						stepNum := i
						label := fmt.Sprintf("步骤 %d", stepNum)
						if segBtn(c, tok, label, st.Step == stepNum) {
							st.Step = stepNum
						}
					}
				})
			})

			v.Column(c).Background(tok.Card).Border(1, tok.Border).Radius(12).Pad(22).Gap(14).Children(func() {
				switch st.Step {
				case 1:
					v.Text(c, "1. 选择或新建个人书库目录").FontSize(15).Bold().Color(tok.Text)
					v.Wrap(c, "Ardea 所有藏书、Wiki 页面、原文锚点与产出文档都保存在本地书库目录中。").FontSize(12.5).Color(tok.TextMuted)
					v.Row(c).Background(tok.CardAlt).Radius(8).PadX(14).PadY(11).Items(v.Center).Children(func() {
						v.Text(c, "当前书库").FontSize(13).Bold().Color(tok.Text).Grow(1)
						v.Text(c, TruncateLabel(orDefault(st.LibraryDir, "尚未选择"), 42)).FontSize(12).Mono().Color(tok.TextMuted)
					})
					v.Row(c).Gap(8).Children(func() {
						if v.Button(c, "选择书库目录...").Small().Outline().Clicked() && act.OnSelectDir != nil {
							act.OnSelectDir()
						}
						v.Spacer(c)
						if v.Button(c, "跳过引导").Small().Ghost().Clicked() && act.OnFinish != nil {
							act.OnFinish()
						}
						if v.Button(c, "下一步 →").Small().Clicked() {
							st.Step = 2
						}
					})
				case 2:
					status := "尚未检测到完整模型配置"
					if st.HasModels {
						status = "已检测到可用 Chat + Embedding 模型"
					}
					v.Text(c, "2. 连接推理大模型与 Embedding").FontSize(15).Bold().Color(tok.Text)
					v.Row(c).Background(tok.CardAlt).Radius(8).PadX(14).PadY(11).Items(v.Center).Children(func() {
						v.Text(c, status).FontSize(13).Color(tok.Text)
					})
					v.Row(c).Gap(8).Children(func() {
						if v.Button(c, "一键导入 Magpie").Small().Clicked() && act.OnImportMagpie != nil {
							act.OnImportMagpie()
						}
						if v.Button(c, "前往设置填写").Small().Outline().Clicked() && act.OnOpenSettings != nil {
							act.OnOpenSettings()
						}
						v.Spacer(c)
						if v.Button(c, "下一步 →").Small().Secondary().Clicked() {
							st.Step = 3
						}
					})
				default:
					v.Text(c, "3. 导入你的第一本电子书").FontSize(15).Bold().Color(tok.Text)
					v.Wrap(c, "支持 EPUB、PDF 与 Markdown。导入后即可在「问答」提问、「Wiki」浏览或生成「产出」。").FontSize(12.5).Color(tok.TextMuted)
					v.Row(c).Gap(8).Children(func() {
						if v.Button(c, "导入电子书...").Icon(IconUpload).Small().Clicked() && act.OnImportBook != nil {
							act.OnImportBook()
						}
						v.Spacer(c)
						if v.Button(c, "进入工作台").Small().Secondary().Clicked() && act.OnFinish != nil {
							act.OnFinish()
						}
					})
				}
			})
		})
	})
}
