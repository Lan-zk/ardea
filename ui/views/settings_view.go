package views

import (
	"fmt"
	"strings"

	"github.com/Lan-zk/ardea/internal/configimport"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/vivaui/viva/gfx"
	v "github.com/vivaui/viva/ui"
)

// SettingsViewState holds all editable configuration fields for the 7-category Settings Center.
type SettingsViewState struct {
	Category string // "general" | "models" | "build" | "schema" | "plugins" | "outputs" | "api"

	LibraryDir string
	DarkMode   bool
	Density    string // "comfortable" | "compact"
	FontSize   v.SliderState

	ChatProvider   string
	ChatBaseURL    string
	ChatModel      string
	FastModel      string
	StrongModel    string
	AuditModel     string
	Temperature    v.SliderState
	MaxConcurrency string
	CacheEnabled   bool
	ChatAPIKey     string
	EmbedProvider  string
	EmbedBaseURL   string
	EmbedModel     string
	EmbedAPIKey    string
	DefaultMode    string // "preview" | "full"
	MaxPageTokens  string
	BudgetUSD      string

	PageTypes      []model.PageTypeSchema
	MagpieSources  []configimport.MagpieSource
	SelectedMagpie int
	ExportDir      string
	ExportStatus   string
	SaveStatus     string

	AppVersion        string
	AppDisplayVersion string
	UpdateStatus      string
	UpdateLatest      string
	UpdateMessage     string
	UpdateProgress    float32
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
	OnCheckUpdates         func()
	OnInstallUpdate        func()
}

var settingsCategories = []struct {
	Key   string
	Label string
	Icon  gfx.Icon
}{
	{"general", "通用与外观", IconSliders},
	{"models", "模型与向量", IconCpu},
	{"build", "构建与检索", IconHealth},
	{"schema", "Schema 与提示词", IconLayers},
	{"plugins", "解析器与插件", IconPlug},
	{"outputs", "产出与导出", IconDownload},
	{"api", "API 与 MCP", IconTerminal},
}

// RenderSettings renders the seamless 7-category Settings Center matching ardea-workbench-b.html.
func RenderSettings(c v.C, tok Tokens, st *SettingsViewState, act SettingsActions) {
	if st.Category == "" {
		st.Category = "general"
	}
	if st.Density == "" {
		st.Density = "comfortable"
	}
	if st.FontSize.Value < 11 || st.FontSize.Value > 18 {
		st.FontSize.Value = 13.5
	}

	v.Row(c).Grow(1).FillHeight().Children(func() {
		// Left category rail (204px, hairline right border).
		v.Column(c).Width(204).Shrink(0).Background(tok.Bg).Pad(12).Gap(2).FillHeight().Children(func() {
			for _, cat := range settingsCategories {
				item := cat
				active := st.Category == item.Key
				bg, fg := tok.Bg, tok.TextMuted
				if active {
					bg, fg = tok.Active, tok.Text
				}
				cCtx := c.Key("scat:" + item.Key)
				row := v.Row(cCtx).Background(bg).Radius(7).PadX(10).PadY(8).Gap(8).Items(v.Center).Hit(v.ID(cCtx), item.Label).Children(func() {
					v.Icon(c, item.Icon).Size(14, 14).Color(fg)
					t := v.Text(c, item.Label).FontSize(12.5).Color(fg)
					if active {
						t.Bold()
					}
				})
				if row.Clicked() {
					st.Category = item.Key
				}
			}
		})

		v.Row(c).Width(1).FillHeight().Background(tok.Border)

		// Right form surface.
		v.Scroll(c).Grow(1).FillHeight().Background(tok.Bg).Children(func() {
			v.Column(c).PadX(32).PadY(22).Gap(12).MaxWidth(760).Children(func() {
				v.Row(c).Items(v.Center).Children(func() {
					v.Text(c, settingsCategoryTitle(st.Category)).FontSize(18).Bold().Color(tok.Text).Grow(1)
					if v.Button(c, "保存配置").Icon(IconCheck).Small().Clicked() && act.OnSaveConfig != nil {
						act.OnSaveConfig()
					}
				})
				if strings.TrimSpace(st.SaveStatus) != "" {
					v.Text(c, st.SaveStatus).FontSize(12).Color(tok.Green)
				}
				v.Row(c).Height(1).FillWidth().Background(tok.BorderSub)

				switch st.Category {
				case "models":
					v.Text(c, "Magpie 快捷导入 (~/.config/magpie)").FontSize(12).Color(tok.TextMuted)
					if len(st.MagpieSources) > 0 {
						settingRow(c, tok, "本地网关与提供商发现", "configimport.DiscoverMagpie", func() {
							v.Flow(c).Gap(6).Children(func() {
								for i, src := range st.MagpieSources {
									idx := i
									if v.Button(c.KeyInt(i), "导入 "+TruncateLabel(src.Name, 14)).Small().Outline().Clicked() && act.OnApplyMagpie != nil {
										act.OnApplyMagpie(idx)
									}
								}
							})
						})
					} else {
						settingRow(c, tok, "本地网关与提供商发现", "configimport.DiscoverMagpie", func() {
							v.Text(c, "未检测到 ~/.config/magpie，请直接填写下方端点").FontSize(12).Color(tok.TextMuted)
						})
					}

					v.Text(c, "对话与推理模型 ([llm] · 密钥隔离于 .ardea.credentials.toml)").FontSize(12).Bold().Color(tok.TextMuted)
					settingRow(c, tok, "接口地址", "llm.base_url", func() {
						v.TextField(c, &st.ChatBaseURL, "", "https://api.openai.com/v1").Width(300)
					})
					settingRow(c, tok, "API 密钥", "llm.api_key (0600)", func() {
						v.TextField(c, &st.ChatAPIKey, "", "留空保持现有凭据").Width(300)
					})
					settingRow(c, tok, "主力模型 (编译/问答)", "llm.strong_model", func() {
						v.TextField(c, &st.ChatModel, "", "gpt-4o / deepseek-v4-pro").Width(300)
					})
					settingRow(c, tok, "快速模型 (抽卡/检索)", "llm.fast_model", func() {
						v.TextField(c, &st.FastModel, "", "留空复用主力模型").Width(300)
					})
					settingRow(c, tok, "独立审计模型 (可选)", "llm.audit_model", func() {
						v.TextField(c, &st.AuditModel, "", "留空沿用 strong_model").Width(300)
					})
					settingRow(c, tok, "缓存与采样温度", "llm.cache_enabled", func() {
						v.Switch(c, &st.CacheEnabled, "启用本地 LLM 文件缓存")
					})

					v.Text(c, "向量嵌入模型 ([embedding] · 更换模型需 Reindex)").FontSize(12).Bold().Color(tok.TextMuted)
					settingRow(c, tok, "Embedding Provider", "embedding.provider", func() {
						v.TextField(c, &st.EmbedProvider, "", "openai").Width(300)
					})
					settingRow(c, tok, "Embedding 模型", "embedding.model", func() {
						v.TextField(c, &st.EmbedModel, "", "text-embedding-3-small").Width(300)
					})
					settingRow(c, tok, "Embedding Base URL", "embedding.base_url", func() {
						v.TextField(c, &st.EmbedBaseURL, "", "留空复用 LLM Base URL").Width(300)
					})

				case "build":
					settingRow(c, tok, "默认编译模式", "build.default_mode", func() {
						v.Choice(c, &st.DefaultMode, []string{"preview", "full"}, func(m string) string {
							if m == "full" {
								return "全量编译 (Full)"
							}
							return "快速预览 (Preview)"
						})
					})
					settingRow(c, tok, "单节切分字数上限", "build.section_max_runes", func() {
						v.TextField(c, &st.MaxPageTokens, "", "4500").Width(240)
					})
					settingRow(c, tok, "单次编译预算上限 (USD)", "build.default_budget_usd", func() {
						v.TextField(c, &st.BudgetUSD, "", "2.00").Width(240)
					})
					settingRow(c, tok, "体检与索引管理", "pipeline.Lint / Reindex", func() {
						if v.Button(c, "前往体检控制台").Small().Outline().Clicked() && act.OnOpenHealth != nil {
							act.OnOpenHealth()
						}
					})

				case "schema":
					if len(st.PageTypes) == 0 {
						v.Wrap(c, "当前使用内置默认类型：概念 (concept)、主题 (topic)、人物 (person)、事件 (event)、命题 (claim)。可在书库 schema/page-types/ 中自定义。").FontSize(12.5).Color(tok.TextMuted)
					} else {
						for i, pt := range st.PageTypes {
							p := pt
							tBg, tFg := WikiTypeBadgeColors(tok, p.Type)
							v.Row(c.KeyInt(i)).Border(1, tok.Border).Radius(8).PadX(14).PadY(10).Gap(10).Items(v.Center).Children(func() {
								Pill(c, WikiTypeLabel(p.Type), tBg, tFg)
								v.Column(c).Gap(2).Grow(1).Children(func() {
									v.Text(c, p.Type).FontSize(13).Bold().Color(tok.Text)
									v.Wrap(c, orDefault(p.Description, "自定义知识条目类型")).FontSize(12).Color(tok.TextMuted)
								})
							})
						}
					}

				case "plugins":
					settingRow(c, tok, "内置与外部导出器", "plugins.exporters", func() {
						v.Text(c, "Obsidian Vault · 静态 HTML · Marp PPT Markdown").FontSize(12).Color(tok.TextMuted)
					})
					settingRow(c, tok, "核心架构约束", "CGO_ENABLED=0 CLI", func() {
						v.Text(c, "纯 Go 核心，无运行时外部脚本强依赖").FontSize(12).Color(tok.TextMuted)
					})

				case "outputs":
					settingRow(c, tok, "导出目标目录", "export.out_dir", func() {
						v.TextField(c, &st.ExportDir, "", "<书库>/export").Width(300)
					})
					settingRow(c, tok, "导出格式操作", "export.Obsidian / HTML", func() {
						v.Row(c).Gap(8).Children(func() {
							if v.Button(c, "导出 Obsidian Vault").Small().Clicked() && act.OnExportObsidian != nil {
								act.OnExportObsidian()
							}
							if v.Button(c, "导出静态 HTML 站").Small().Outline().Clicked() && act.OnExportHTML != nil {
								act.OnExportHTML()
							}
						})
					})
					if strings.TrimSpace(st.ExportStatus) != "" {
						v.Text(c, strings.TrimSpace(st.ExportStatus)).FontSize(12).Color(tok.Green)
					}

				case "api":
					v.Column(c).Background(tok.CardAlt).Border(1, tok.Border).Radius(8).Pad(14).Gap(6).Children(func() {
						v.Text(c, "CLI 与本地 MCP 服务等价命令").FontSize(13).Bold().Color(tok.Text)
						v.Wrap(c, "• ardea build --mode preview\n• ardea query \"跨书核心概念对比\"\n• ardea lint\n• ardea export obsidian ./vault").FontSize(12).Mono().Color(tok.TextMuted)
					})

				default: // "general"
					settingRow(c, tok, "深色 Charcoal Ink 主题", "desktop.dark_mode", func() {
						if v.Switch(c, &st.DarkMode, "").Changed() && act.OnThemeOrLayoutChanged != nil {
							act.OnThemeOrLayoutChanged()
						}
					})
					settingRow(c, tok, "界面排版密度", "desktop.density", func() {
						if v.Choice(c, &st.Density, []string{"comfortable", "compact"}, func(d string) string {
							if d == "compact" {
								return "紧凑 (Compact)"
							}
							return "舒适 (Comfortable)"
						}).Changed() && act.OnThemeOrLayoutChanged != nil {
							act.OnThemeOrLayoutChanged()
						}
					})
					settingRow(c, tok, fmt.Sprintf("正文字号 (%.0f px)", st.FontSize.Value), "desktop.font_size", func() {
						if v.Slider(c, &st.FontSize).Range(11, 16).Step(1).Width(220).Changed() && act.OnThemeOrLayoutChanged != nil {
							act.OnThemeOrLayoutChanged()
						}
					})
					settingRow(c, tok, "当前书库目录", TruncateLabel(st.LibraryDir, 40), func() {
						if v.Button(c, "切换书库目录").Small().Outline().Clicked() && act.OnSwitchLibrary != nil {
							act.OnSwitchLibrary()
						}
					})
					verText := orDefault(st.AppDisplayVersion, "dev")
					if st.AppVersion != "" && st.AppVersion != "0.0.0" {
						verText = fmt.Sprintf("%s (%s)", verText, st.AppVersion)
					}
					settingRow(c, tok, "应用版本与自动更新 · "+verText, orDefault(st.UpdateMessage, "通过 Ed25519 签名通道检查应用内更新"), func() {
						v.Column(c).Gap(6).Items(v.End).Children(func() {
							v.Row(c).Gap(8).Items(v.Center).Children(func() {
								checking := st.UpdateStatus == "checking" || st.UpdateStatus == "downloading" || st.UpdateStatus == "installing"
								if v.Button(c, "检查更新").Small().Outline().Disabled(checking).Clicked() && act.OnCheckUpdates != nil {
									act.OnCheckUpdates()
								}
								if st.UpdateStatus == "available" {
									if v.Button(c, "下载并安装 "+st.UpdateLatest).Small().Clicked() && act.OnInstallUpdate != nil {
										act.OnInstallUpdate()
									}
								}
							})
							if st.UpdateStatus == "downloading" {
								v.Progress(c, st.UpdateProgress).Width(220)
							}
						})
					})
				}
			})
		})
	})
}

func settingRow(c v.C, tok Tokens, label, sub string, right func()) {
	v.Column(c).Children(func() {
		v.Row(c).PadY(10).Gap(16).Items(v.Center).Children(func() {
			v.Column(c).Gap(2).Width(240).Shrink(0).Children(func() {
				v.Text(c, label).FontSize(13).Bold().Color(tok.Text)
				v.Text(c, sub).FontSize(11).Mono().Color(tok.TextFaint)
			})
			v.Row(c).Grow(1).Justify(v.End).Children(func() {
				right()
			})
		})
		v.Row(c).Height(1).FillWidth().Background(tok.BorderSub)
	})
}

func settingsCategoryTitle(cat string) string {
	for _, sc := range settingsCategories {
		if sc.Key == cat {
			return sc.Label
		}
	}
	return "设置"
}
