package views

import (
	"fmt"

	"github.com/vivaui/viva/gfx"
	v "github.com/vivaui/viva/ui"
)

// OnboardingState holds state for the 3-step first-run onboarding flow.
type OnboardingState struct {
	Step       int // 1, 2, 3
	LibraryDir string
	HasBooks   bool
	HasModels  bool
	HasMagpie  bool
}

// OnboardingActions wires onboarding step actions to the app controller.
type OnboardingActions struct {
	OnSelectDir    func()
	OnImportMagpie func()
	OnOpenSettings func()
	OnImportBook   func()
	OnFinish       func()
}

// RenderOnboarding renders the centered 3-step guided setup flow.
func RenderOnboarding(tok Tokens, st *OnboardingState, act OnboardingActions) {
	if st.Step < 1 || st.Step > 3 {
		st.Step = 1
	}

	v.Column().Grow(1).Fill().Justify(v.Center).Items(v.Center).Pad(24).Children(func() {
		v.Column().Width(660).Gap(18).Children(func() {
			v.Row().Items(v.Center).Gap(12).Children(func() {
				v.Image(BrandBitmap()).Size(42, 42).Radius(10)
				v.Column().Gap(2).Grow(1).Children(func() {
					v.Text("欢迎使用 Ardea").FontSize(24).Weight(gfx.WeightSemibold).Color(tok.Text)
					v.Text("三步开启你的个人书房").FontSize(12.5).Color(tok.TextMuted)
				})
				v.Row().Background(tok.CardAlt).Border(1, tok.BorderSub).Radius(8).Pad(3).Gap(2).Children(func() {
					for i := 1; i <= 3; i++ {
						stepNum := i
						done := (stepNum == 1 && st.LibraryDir != "") || (stepNum == 2 && st.HasModels) || (stepNum == 3 && st.HasBooks)
						label := fmt.Sprintf("步骤 %d", stepNum)
						if done && st.Step != stepNum {
							label = fmt.Sprintf("✓ %d", stepNum)
						}
						if segBtn(tok, label, st.Step == stepNum) {
							st.Step = stepNum
						}
					}
				})
			})

			card := PaperSurface(tok, v.Column().Pad(28).Gap(16), 18)
			card.Children(func() {
				switch st.Step {
				case 1:
					v.Text("1. 选择个人书库目录").FontSize(15).Bold().Color(tok.Text)
					v.Wrap("你的电子书、Wiki 条目、批注、证据板与导出产出都会安全保存在这个本地文件夹里。").FontSize(12.5).Color(tok.TextMuted)
					v.Row().Background(tok.CardAlt).Radius(8).PadX(14).PadY(11).Items(v.Center).Children(func() {
						v.Text("当前目录").FontSize(13).Bold().Color(tok.Text).Grow(1)
						v.Text(TruncateLabel(orDefault(st.LibraryDir, "尚未选择"), 42)).FontSize(12).Mono().Color(tok.TextMuted)
					})
					v.Flow().Gap(8).Items(v.Center).Children(func() {
						if v.Button("选择目录...").Small().Outline().Clicked() && act.OnSelectDir != nil {
							act.OnSelectDir()
						}
						v.Spacer()
						if v.Button("跳过引导").Small().Ghost().Clicked() && act.OnFinish != nil {
							act.OnFinish()
						}
						if v.Button("下一步 →").Small().Primary().Clicked() {
							st.Step = 2
						}
					})
				case 2:
					status := "尚未配置 AI 模型（可随时在设置中开启）"
					if st.HasModels {
						status = "已连接对话与推理模型"
					}
					v.Text("2. 连接 AI 模型（可选，随时可配）").FontSize(15).Bold().Color(tok.Text)
					v.Wrap("对话模型负责知识归纳、跨书问答与可选 AI 扩词检索。暂不配置也可直接导入读书、做批注与本地全文搜索。").FontSize(12.5).Color(tok.TextMuted)
					v.Row().Background(tok.CardAlt).Radius(8).PadX(14).PadY(11).Items(v.Center).Children(func() {
						v.Text(status).FontSize(13).Color(tok.Text)
					})
					v.Flow().Gap(8).Items(v.Center).Children(func() {
						if st.HasMagpie {
							if v.Button("从本机已有配置一键导入").Small().Clicked() && act.OnImportMagpie != nil {
								act.OnImportMagpie()
							}
						}
						if v.Button("前往配置模型").Small().Outline().Clicked() && act.OnOpenSettings != nil {
							act.OnOpenSettings()
						}
						v.Spacer()
						skipLbl := "暂不配置，先去读书 →"
						if st.HasModels {
							skipLbl = "下一步 →"
						}
						if v.Button(skipLbl).Small().Secondary().Clicked() {
							st.Step = 3
						}
					})
				default:
					v.Text("3. 导入电子书，开始阅读").FontSize(15).Bold().Color(tok.Text)
					v.Wrap("支持 EPUB、PDF、Markdown 与 TXT。导入后立即可精读、做批注与关键词搜索；需要自动生成 Wiki 与知识地图时，在书库点击「AI 整理」即可。").FontSize(12.5).Color(tok.TextMuted)
					v.Flow().Gap(8).Items(v.Center).Children(func() {
						if v.Button("导入电子书...").Icon(IconUpload).Small().Primary().Clicked() && act.OnImportBook != nil {
							act.OnImportBook()
						}
						v.Spacer()
						if v.Button("进入书库").Small().Secondary().Clicked() && act.OnFinish != nil {
							act.OnFinish()
						}
					})
				}
			})
		})
	})
}
