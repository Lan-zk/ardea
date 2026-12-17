package views

import (
	"fmt"
	"strings"

	"github.com/Lan-zk/ardea/internal/configimport"
	"github.com/Lan-zk/ardea/internal/model"
	v "github.com/vivaui/viva/ui"
)

// SettingsViewState holds all editable configuration fields for the 7-category Settings Center.
type SettingsViewState struct {
	Category string // "general" | "models" | "build" | "schema" | "plugins" | "outputs" | "api"

	LibraryDir string
	DarkMode   bool
	Density    string // "comfortable" | "compact"
	FontSize   v.SliderState

	ChatProvider  string
	ChatBaseURL   string
	ChatModel     string
	ChatAPIKey    string
	EmbedProvider string
	EmbedBaseURL  string
	EmbedModel    string
	EmbedAPIKey   string
	DefaultMode   string // "preview" | "full"
	MaxPageTokens string
	BudgetUSD     string

	PageTypes      []model.PageTypeSchema
	MagpieSources  []configimport.MagpieSource
	SelectedMagpie int
	ExportDir      string
	ExportStatus   string
	SaveStatus     string
}

// SettingsActions wires Settings Center controls to the app controller.
type SettingsActions struct {
	OnThemeOrLayoutChanged func()
	OnSwitchLibrary        func()
	OnApplyMagpie          func(idx int)
	OnSaveConfig           func()
	OnExportObsidian       func()
	OnExportHTML           func()
	OnOpenHealth           func()
}

var settingsCategories = []struct {
	Key   string
	Label string
}{
	{"general", "通用与外观"},
	{"models", "模型与凭据"},
	{"build", "编译与检索"},
	{"schema", "知识结构 Schema"},
	{"plugins", "插件与扩展"},
	{"outputs", "导出与产出"},
	{"api", "CLI 与本地服务"},
}

// RenderSettings renders the 7-category Settings Center.
func RenderSettings(c v.C, tok Tokens, st *SettingsViewState, act SettingsActions) {
	if st.Category == "" {
		st.Category = "general"
	}
	if st.Density == "" {
		st.Density = "comfortable"
	}
	if st.FontSize.Value < 11 || st.FontSize.Value > 18 {
		st.FontSize.Value = 13
	}

	v.Row(c).Gap(12).Pad(14).Grow(1).Children(func() {
		v.Column(c).Width(196).Background(tok.Surface).Border(1, tok.BorderSub).Radius(tok.Radius).PadX(10).PadY(12).Gap(8).FillHeight().Children(func() {
			v.Text(c, "设置中心").FontSize(15).Bold().Color(tok.Text)
			v.Divider(c)
			v.Column(c).Gap(4).Children(func() {
				for _, cat := range settingsCategories {
					item := cat
					if modeBtn(c, item.Label, st.Category == item.Key) {
						st.Category = item.Key
					}
				}
			})
		})

		v.Column(c).Background(tok.Surface).Border(1, tok.BorderSub).Radius(tok.Radius).PadX(22).PadY(18).Grow(1).FillHeight().Children(func() {
			v.Scroll(c).Grow(1).Children(func() {
				v.Column(c).Gap(10).Children(func() {
					switch st.Category {
					case "models":
						v.Text(c, "模型与凭据配置").FontSize(16).Bold().Color(tok.Text)
						v.Wrap(c, "API Key 仅写入 .ardea.credentials.toml（权限 0600），ardea.toml 保持零明文密钥。").FontSize(12).Color(tok.TextMuted)
						if len(st.MagpieSources) > 0 {
							v.Column(c).Background(tok.AccentSoft).Radius(tok.Radius).PadX(12).PadY(10).Gap(6).Children(func() {
								v.Text(c, "发现本地 Magpie 配置（自动脱敏导入）").FontSize(12).Bold().Color(tok.Text)
								v.Flow(c).Gap(6).Children(func() {
									for i, src := range st.MagpieSources {
										idx := i
										if v.Button(c.KeyInt(i), "导入 "+TruncateLabel(src.Name, 16)).Small().Secondary().Clicked() && act.OnApplyMagpie != nil {
											act.OnApplyMagpie(idx)
										}
									}
								})
							})
						} else {
							v.Text(c, "未检测到本地 Magpie 配置文件，可直接在下方填写模型端点与 API Key。").FontSize(12).Color(tok.TextMuted)
						}

						v.Column(c).Background(tok.Card).Border(1, tok.BorderSub).Radius(tok.Radius).PadX(14).PadY(12).Gap(8).Children(func() {
							v.Text(c, "推理大模型 (Chat / Reasoning)").FontSize(13).Bold().Color(tok.Text)
							v.Row(c).Gap(8).Children(func() {
								v.TextField(c, &st.ChatProvider, "", "Provider (openai / anthropic)").Width(180)
								v.TextField(c, &st.ChatModel, "", "模型名称 (如 gpt-4o)").Grow(1)
							})
							v.TextField(c, &st.ChatBaseURL, "", "Base URL (如 https://api.openai.com/v1)")
							v.TextField(c, &st.ChatAPIKey, "", "API Key (留空则保持现有凭据)")
						})

						v.Column(c).Background(tok.Card).Border(1, tok.BorderSub).Radius(tok.Radius).PadX(14).PadY(12).Gap(8).Children(func() {
							v.Text(c, "语义向量模型 (Embedding)").FontSize(13).Bold().Color(tok.Text)
							v.Row(c).Gap(8).Children(func() {
								v.TextField(c, &st.EmbedProvider, "", "Provider").Width(180)
								v.TextField(c, &st.EmbedModel, "", "模型名称 (如 text-embedding-3-small)").Grow(1)
							})
							v.TextField(c, &st.EmbedBaseURL, "", "Base URL")
							v.TextField(c, &st.EmbedAPIKey, "", "Embedding API Key (可选，留空复用 Chat Key)")
						})

						v.Row(c).Gap(10).Items(v.Center).Children(func() {
							if v.Button(c, "保存模型与凭据").Clicked() && act.OnSaveConfig != nil {
								act.OnSaveConfig()
							}
							v.Text(c, st.SaveStatus).FontSize(12).Color(tok.Green)
						})

					case "build":
						v.Text(c, "编译与检索策略").FontSize(16).Bold().Color(tok.Text)
						v.Column(c).Background(tok.Card).Border(1, tok.BorderSub).Radius(tok.Radius).PadX(16).PadY(14).Gap(8).Children(func() {
							v.Text(c, "默认编译模式").FontSize(13).Bold().Color(tok.Text)
							v.Choice(c, &st.DefaultMode, []string{"preview", "full"}, func(m string) string {
								if m == "full" {
									return "全量编译 (Full)"
								}
								return "快速预览 (Preview)"
							})
							v.Row(c).Gap(8).Children(func() {
								v.TextField(c, &st.MaxPageTokens, "", "单页容量上限 Tokens (默认 2400)").Grow(1)
								v.TextField(c, &st.BudgetUSD, "", "单次编译预算上限 USD").Grow(1)
							})
						})
						v.Row(c).Gap(8).Children(func() {
							if v.Button(c, "保存编译配置").Clicked() && act.OnSaveConfig != nil {
								act.OnSaveConfig()
							}
							if v.Button(c, "前往体检与编译台").Secondary().Clicked() && act.OnOpenHealth != nil {
								act.OnOpenHealth()
							}
						})

					case "schema":
						v.Text(c, "知识结构 Schema（Wiki 类型定义）").FontSize(16).Bold().Color(tok.Text)
						if len(st.PageTypes) == 0 {
							v.Wrap(c, "使用内置默认类型：概念 (concept)、主题 (topic)、人物 (person)、事件 (event)、命题 (claim)。可在书库 schema/wiki.yaml 中扩展。").FontSize(12).Color(tok.TextMuted)
						} else {
							for i, pt := range st.PageTypes {
								p := pt
								tBg, tFg := WikiTypeBadgeColors(tok, p.Type)
								v.Column(c.KeyInt(i)).Background(tok.Card).Border(1, tok.BorderSub).Radius(tok.Radius).PadX(12).PadY(10).Gap(4).Children(func() {
									v.Row(c).Gap(8).Items(v.Center).Children(func() {
										Pill(c, WikiTypeLabel(p.Type), tBg, tFg)
										v.Text(c, p.Type).FontSize(12).Bold().Color(tok.Text)
									})
									v.Wrap(c, orDefault(p.Description, "自定义知识条目类型")).FontSize(12).Color(tok.TextMuted)
								})
							}
						}

					case "plugins":
						v.Text(c, "插件与扩展").FontSize(16).Bold().Color(tok.Text)
						v.Column(c).Background(tok.Card).Border(1, tok.BorderSub).Radius(tok.Radius).PadX(16).PadY(14).Gap(6).Children(func() {
							v.Text(c, "纯 Go 核心 + 外部扩展槽位").FontSize(13).Bold().Color(tok.Text)
							v.Wrap(c, "当前已启用：Obsidian Vault 导出器、静态 HTML 导出器、Marp PPT Markdown 生成器。更多格式解析与自动化钩子可通过 ardea.toml 配置。").FontSize(12).Color(tok.TextMuted)
						})

					case "outputs":
						v.Text(c, "导出与知识库分发").FontSize(16).Bold().Color(tok.Text)
						v.Column(c).Background(tok.Card).Border(1, tok.BorderSub).Radius(tok.Radius).PadX(16).PadY(14).Gap(10).Children(func() {
							v.Text(c, "导出目标目录").FontSize(13).Bold().Color(tok.Text)
							v.TextField(c, &st.ExportDir, "", "输出目录路径（默认 <书库>/export）")
							v.Row(c).Gap(8).Children(func() {
								if v.Button(c, "导出 Obsidian Vault").Clicked() && act.OnExportObsidian != nil {
									act.OnExportObsidian()
								}
								if v.Button(c, "导出静态 HTML 站").Secondary().Clicked() && act.OnExportHTML != nil {
									act.OnExportHTML()
								}
							})
							if strings.TrimSpace(st.ExportStatus) != "" {
								v.Text(c, strings.TrimSpace(st.ExportStatus)).FontSize(12).Color(tok.Green)
							}
						})

					case "api":
						v.Text(c, "CLI 与本地接口").FontSize(16).Bold().Color(tok.Text)
						v.Column(c).Background(tok.Card).Border(1, tok.BorderSub).Radius(tok.Radius).PadX(16).PadY(14).Gap(6).Children(func() {
							v.Text(c, "常用等价 CLI 命令（与桌面端共享同一书库状态）").FontSize(13).Bold().Color(tok.Text)
							v.Wrap(c, "• ardea build --mode preview\n• ardea query \"跨书核心概念对比\"\n• ardea lint\n• ardea export obsidian ./vault").FontSize(12).Color(tok.TextMuted)
						})

					default: // "general"
						v.Text(c, "通用与外观设置").FontSize(16).Bold().Color(tok.Text)
						v.Column(c).Background(tok.Card).Border(1, tok.BorderSub).Radius(tok.Radius).PadX(16).PadY(14).Gap(10).Children(func() {
							v.Text(c, "界面主题与排版").FontSize(13).Bold().Color(tok.Text)
							if v.Switch(c, &st.DarkMode, "深色 Charcoal Ink 主题").Changed() && act.OnThemeOrLayoutChanged != nil {
								act.OnThemeOrLayoutChanged()
							}
							if v.Choice(c, &st.Density, []string{"comfortable", "compact"}, func(d string) string {
								if d == "compact" {
									return "紧凑密度 (Compact)"
								}
								return "舒适密度 (Comfortable)"
							}).Changed() && act.OnThemeOrLayoutChanged != nil {
								act.OnThemeOrLayoutChanged()
							}
							v.Row(c).Gap(10).Items(v.Center).Children(func() {
								v.Text(c, fmt.Sprintf("正文字号：%.0f px", st.FontSize.Value)).FontSize(12).Color(tok.TextMuted).Width(120)
								if v.Slider(c, &st.FontSize).Range(11, 16).Step(1).Grow(1).Changed() && act.OnThemeOrLayoutChanged != nil {
									act.OnThemeOrLayoutChanged()
								}
							})
							if v.Button(c, "应用外观设置").Small().Secondary().Clicked() && act.OnThemeOrLayoutChanged != nil {
								act.OnThemeOrLayoutChanged()
							}
						})

						v.Row(c).Background(tok.Card).Border(1, tok.BorderSub).Radius(tok.Radius).PadX(16).PadY(14).Items(v.Center).Children(func() {
							v.Column(c).Gap(4).Grow(1).Children(func() {
								v.Text(c, "当前书库位置").FontSize(13).Bold().Color(tok.Text)
								v.Text(c, TruncateLabel(st.LibraryDir, 56)).FontSize(12).Color(tok.TextMuted)
							})
							if v.Button(c, "切换书库目录").Small().Secondary().Clicked() && act.OnSwitchLibrary != nil {
								act.OnSwitchLibrary()
							}
						})
					}
				})
			})
		})
	})
}
