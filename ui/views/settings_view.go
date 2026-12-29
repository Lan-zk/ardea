package views

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/Lan-zk/ardea/internal/configimport"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/vivaui/viva/gfx"
	v "github.com/vivaui/viva/ui"
)

// PluginInfo is one machine-registered parser plugin shown in Settings.
type PluginInfo struct {
	ID                  string
	Name                string
	Description         string
	Version             string
	Source              string
	Processing          string
	Digest              string
	Enabled             bool
	LibraryGranted      bool
	Command             string
	Args                []string
	Extensions          []string
	Capabilities        []string
	AllowAuto           bool
	TimeoutSec          int
	EnvPass             []string
	OCRFallback         string
	OCRTarget           bool
	ByProfile           []string
	ByExt               []string
	HasSettings         bool
	ConfigStatus        string // "not_applicable" | "incomplete" | "invalid" | "ready"
	ConfigRev           int
	ConfigTrustDigest   string
	EffectiveProcessing string
	ActiveEndpoints     []string
	GrantStatus         string // "not_granted" | "granted" | "stale"

	Testing    bool
	TestStatus string // "" | "pass" | "warn" | "fail"
	TestErrors []string
	PurgeData  bool
}

// PluginInstallPreview is the human-readable confirmation card for a plugin package.
type PluginInstallPreview struct {
	ID             string
	Name           string
	Version        string
	Description    string
	Author         string
	Extensions     []string
	Processing     string
	TotalBytes     int64
	FileCount      int
	Digest         string
	Conflict       bool
	Upgrade        bool
	ExistingSource string
	OldVersion     string
	OldDigest      string
}

// PluginGrantPrompt asks for a single-library authorization before saving scene settings.
type PluginGrantPrompt struct {
	PluginID   string
	PluginName string
	Purposes   []string
	Message    string

	LibraryName         string
	Purpose             string
	Scope               string
	Trigger             string
	Processing          string
	ActiveEndpoints     []string
	HasInsecureHTTP     bool
	ExpectedDigest      string
	ExpectedConfigRev   int
	ExpectedTrustDigest string
}

// PluginConfigOption is one select choice with its human description.
type PluginConfigOption struct {
	Value       string
	Label       string
	Description string
	Processing  string
}

// PluginConfigCondition mirrors show_when for dynamic field visibility.
type PluginConfigCondition struct {
	Key    string
	Values []string
}

// PluginConfigFieldState is one editable setting rendered natively from the plugin schema.
type PluginConfigFieldState struct {
	Key         string
	Type        string
	Label       string
	Description string
	Placeholder string
	Group       string
	Required    bool
	Readonly    bool
	PathKind    string
	Min         *float64
	Max         *float64
	Default     any
	Options     []PluginConfigOption
	ShowWhen    *PluginConfigCondition

	Visible      bool
	Error        string
	SecretStatus string // "unset" | "set" | "detached"
	Text         string
	Bool         bool
	Choice       string
	Secret       string
}

// PluginConfigPageState is the dedicated configuration page for one plugin.
type PluginConfigPageState struct {
	PluginID            string
	PluginName          string
	PluginVersion       string
	ExpectedConfigRev   int
	EffectiveProcessing string
	BaseProcessing      string
	ConfigStatus        string
	ConfigTrustDigest   string
	HasInsecureHTTP     bool
	Fields              []PluginConfigFieldState
	Values              map[string]any
	SecretInputs        map[string]string
	ClearedSecrets      map[string]bool
	SaveError           string
	SaveStatus          string
	Busy                bool
	lastTrustSignature  string
}

func (pc *PluginConfigPageState) fieldByKey(key string) *PluginConfigFieldState {
	for i := range pc.Fields {
		if pc.Fields[i].Key == key {
			return &pc.Fields[i]
		}
	}
	return nil
}

func (pc *PluginConfigPageState) liveFieldString(f *PluginConfigFieldState) string {
	switch f.Type {
	case "select":
		return f.Choice
	case "bool":
		return strconv.FormatBool(f.Bool)
	default:
		return f.Text
	}
}

func (pc *PluginConfigPageState) fieldVisible(f *PluginConfigFieldState) bool {
	if f.ShowWhen == nil {
		return true
	}
	parent := pc.fieldByKey(f.ShowWhen.Key)
	if parent == nil || !pc.fieldVisible(parent) {
		return false
	}
	cur := pc.liveFieldString(parent)
	for _, want := range f.ShowWhen.Values {
		if cur == want {
			return true
		}
	}
	return false
}

// RefreshDerived recomputes live visibility, effective processing, values and secret inputs.
func (pc *PluginConfigPageState) RefreshDerived() {
	if pc.Values == nil {
		pc.Values = map[string]any{}
	}
	if pc.SecretInputs == nil {
		pc.SecretInputs = map[string]string{}
	}
	if pc.ClearedSecrets == nil {
		pc.ClearedSecrets = map[string]bool{}
	}
	base := strings.ToLower(strings.TrimSpace(pc.BaseProcessing))
	if base == "" {
		base = "local"
	}
	pc.EffectiveProcessing = base
	for i := range pc.Fields {
		f := &pc.Fields[i]
		if f.Type != "select" {
			continue
		}
		hasProcessing := false
		for _, o := range f.Options {
			if strings.TrimSpace(o.Processing) != "" {
				hasProcessing = true
				break
			}
		}
		if !hasProcessing {
			continue
		}
		for _, o := range f.Options {
			if o.Value == f.Choice {
				if p := strings.TrimSpace(o.Processing); p != "" {
					pc.EffectiveProcessing = p
				}
				break
			}
		}
	}
	for i := range pc.Fields {
		f := &pc.Fields[i]
		f.Visible = pc.fieldVisible(f)
	}
	var trustSig strings.Builder
	trustSig.WriteString(pc.EffectiveProcessing)
	for i := range pc.Fields {
		f := &pc.Fields[i]
		if f.Visible && f.Type == "url" {
			trustSig.WriteByte('\x00')
			trustSig.WriteString(f.Key)
			trustSig.WriteByte('=')
			trustSig.WriteString(strings.TrimSpace(f.Text))
		}
	}
	sig := trustSig.String()
	if pc.lastTrustSignature != "" && pc.lastTrustSignature != sig {
		for i := range pc.Fields {
			if pc.Fields[i].Type == "secret" {
				pc.Fields[i].Secret = ""
			}
		}
		pc.SecretInputs = map[string]string{}
	}
	pc.lastTrustSignature = sig
	values := map[string]any{}
	secrets := map[string]string{}
	insecure := false
	for i := range pc.Fields {
		f := &pc.Fields[i]
		if !f.Visible {
			continue
		}
		if f.Type == "secret" {
			if f.Secret != "" {
				secrets[f.Key] = f.Secret
				delete(pc.ClearedSecrets, f.Key)
			}
			continue
		}
		if f.Readonly {
			continue
		}
		switch f.Type {
		case "select":
			if f.Choice != "" {
				values[f.Key] = f.Choice
			}
		case "bool":
			values[f.Key] = f.Bool
		case "int":
			raw := strings.TrimSpace(f.Text)
			if raw != "" {
				if n, err := strconv.ParseInt(raw, 10, 64); err == nil {
					values[f.Key] = n
				} else {
					values[f.Key] = raw
				}
			}
		case "number":
			raw := strings.TrimSpace(f.Text)
			if raw != "" {
				if n, err := strconv.ParseFloat(raw, 64); err == nil {
					values[f.Key] = n
				} else {
					values[f.Key] = raw
				}
			}
		case "url":
			raw := strings.TrimSpace(f.Text)
			if raw != "" {
				values[f.Key] = raw
				if endpointIsInsecure(raw) {
					insecure = true
				}
			}
		case "path":
			raw := strings.TrimSpace(f.Text)
			if raw != "" {
				values[f.Key] = raw
			}
		default:
			values[f.Key] = f.Text
		}
	}
	pc.Values = values
	pc.SecretInputs = secrets
	pc.HasInsecureHTTP = insecure
}

func endpointIsInsecure(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	return err == nil && strings.EqualFold(u.Scheme, "http") && u.Hostname() != ""
}

// PluginRegisterInput captures one user-entered machine parser entry for plugins.toml.
type PluginRegisterInput struct {
	ID           string
	Command      string
	Args         []string
	Extensions   []string
	Capabilities []string
	EnvPass      []string
	AllowAuto    bool
	TimeoutSec   int
}

// PluginDoctorResult is one static or real-sample doctor check outcome.
type PluginDoctorResult struct {
	ID         string
	Executable string
	OK         bool
	Ran        bool
	DigitalOK  bool
	ScanOK     bool
	Errors     []string
}

// SettingsViewState holds all editable configuration fields for the 7-category Settings Center.
type SettingsViewState struct {
	Category string // "general" | "models" | "build" | "schema" | "plugins" | "outputs" | "api"

	LibraryDir      string
	RecentLibraries []LibrarySwitchOption
	ShowNewLib      bool
	NewLibName      string
	NewLibDir       string
	DarkMode        bool
	Density         string // "comfortable" | "compact"
	FontSize        v.SliderState
	UIFont          string
	ReadingFont     string
	MonoFont        string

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
	DefaultMode    string // "preview" | "full"
	MaxPageTokens  string
	BudgetUSD      string

	PageTypes      []model.PageTypeSchema
	MagpieSources  []configimport.MagpieSource
	SelectedMagpie int
	ExportDir      string
	ExportStatus   string
	ExportLastPath string
	SaveStatus     string

	AppVersion           string
	AppDisplayVersion    string
	UpdateSource         string // "auto" | "cnb" | "github"
	AutoCheckUpdates     bool
	SkippedUpdateVersion string
	UpdateStatus         string
	UpdateLatest         string
	UpdateMessage        string
	UpdateProgress       float32
	UpdateSourceLabel    string
	UpdateNotesURL       string
	UpdateAssetName      string
	UpdateAssetSize      int64

	FontPreview MarkdownBlockState

	// Editable Schema & Prompts state.
	SchemaSubTab        string // "page_types" | "prompts" | "wiki_rules"
	SelectedPageType    string
	NewPageTypeMode     bool
	EditPTType          string
	EditPTDirectory     string
	EditPTTitlePrefix   string
	EditPTDescription   string
	EditPTSections      string
	EditPTPromptFile    string
	PromptNames         []string
	PromptBodies        map[string]string
	SelectedPrompt      string
	EditPromptBody      string
	WikiRequireAnchor   bool
	WikiMaxCards        string
	WikiEpistemicLabels string
	WikiStanceValues    string
	WikiPinnedPages     []string
	SchemaStatus        string

	// Parser plugin management state.
	Plugins           []PluginInfo
	PluginsConfigPath string
	PluginWarnings    []string
	ParserOCRFallback string
	ParserOCRParser   string
	ParserByExt       string
	ParserByProfile   string
	PluginDoctor      []PluginDoctorResult
	PluginDoctorRan   bool
	PluginDoctorReal  bool
	PluginStatusMsg   string

	PluginInstall     *PluginInstallPreview
	PluginInstallBusy bool
	PluginInstallErr  string
	PluginGrantPrompt *PluginGrantPrompt
	PluginConfig      *PluginConfigPageState
	ShowDevPlugins    bool

	// In-app machine plugin registration form (writes to plugins.toml only).
	ShowAddPluginForm  bool
	NewPluginID        string
	NewPluginCommand   string
	NewPluginArgs      string
	NewPluginExts      string
	NewPluginCaps      string
	NewPluginEnvPass   string
	NewPluginTimeout   string
	NewPluginAllowAuto bool
}

// SettingsActions wires Settings Center controls to the app controller.
type SettingsActions struct {
	OnThemeOrLayoutChanged func()
	OnSwitchLibrary        func()
	OnSelectLibrary        func(dir string)
	OnCreateLibrary        func(name, dir string)
	OnApplyMagpie          func(idx int)
	OnSaveConfig           func()
	OnExportObsidian       func()
	OnExportHTML           func()
	OnRevealPath           func(path string)
	OnOpenHealth           func()
	OnOpenOnboarding       func()
	OnCheckUpdates         func()
	OnInstallUpdate        func()
	OnSetUpdateSource      func(string)
	OnSetAutoCheckUpdates  func(bool)
	OnSkipUpdate           func()
	OnCancelUpdateDownload func()
	OnOpenUpdateNotes      func()

	OnSavePageType   func(pt model.PageTypeSchema)
	OnDeletePageType func(typeName string)
	OnResetPageType  func(typeName string)
	OnSavePrompt     func(name, content string)
	OnResetPrompt    func(name string)
	OnSaveWikiRules  func(cfg model.SchemaWikiConfig)
	OnResetWikiRules func()

	OnPickPluginPackage    func()
	OnConfirmPluginInstall func()
	OnCancelPluginInstall  func()
	OnTestPlugin           func(id string)
	OnCancelPluginTest     func(id string)
	OnSetPluginEnabled     func(id string, enabled bool)
	OnUninstallPlugin      func(id string, purgeData bool)
	OnOpenPluginConfig     func(id string)
	OnClosePluginConfig    func()
	OnSavePluginConfig     func(testAfter bool)
	OnPickPluginConfigPath func(key string)

	OnSaveScenePolicy    func(cfg model.ParsersConfig)
	OnConfirmPluginGrant func()
	OnCancelPluginGrant  func()

	OnSaveParserPolicy func(cfg model.ParsersConfig)
	OnRunPluginDoctor  func(runCheck bool)
	OnRegisterPlugin   func(in PluginRegisterInput)
	OnTogglePluginAuto func(id string, allowAuto bool)
	OnRemovePlugin     func(id string)
}

var settingsCategories = []struct {
	Key     string
	Label   string
	Icon    gfx.Icon
	ProOnly bool
}{
	{"general", "通用与外观", IconSliders, false},
	{"models", "AI 模型", IconCpu, false},
	{"build", "整理与维护", IconHealth, false},
	{"plugins", "文档解析与识别", IconPlug, false},
	{"outputs", "导出与备份", IconDownload, false},
	{"schema", "Wiki 模板与提示词", IconLayers, true},
	{"api", "外部接入与命令行", IconTerminal, true},
}

// RenderSettings renders the Settings Center with core and advanced groups.
func RenderSettings(tok Tokens, st *SettingsViewState, act SettingsActions) {
	if st.Category == "" {
		st.Category = "general"
	}
	if st.Density == "" {
		st.Density = "comfortable"
	}
	if st.FontSize.Value < 11 || st.FontSize.Value > 18 {
		st.FontSize.Value = 13.5
	}

	v.Row().Grow(1).FillHeight().Children(func() {
		// Left category rail (204px, hairline right border).
		v.Column().Width(220).Shrink(0).Background(tok.Paper).PadX(14).PadY(14).Gap(2).FillHeight().Children(func() {
			drawnAdvHeader := false
			for _, cat := range settingsCategories {
				if cat.ProOnly && !drawnAdvHeader {
					drawnAdvHeader = true
					v.Row().PadSides(8, 0, 4, 0).Children(func() {
						v.Row().Height(1).FillWidth().Background(tok.BorderSub)
					})
					v.Text("进阶配置").FontSize(10.5).Color(tok.TextFaint).PadX(10).PadY(2)
				}
				item := cat
				active := st.Category == item.Key
				bg, fg := gfx.RGBA(0, 0, 0, 0), tok.TextMuted
				if active {
					bg, fg = tok.AccentSoft, tok.AccentText
				}
				v.Key("scat:" + item.Key)
				row := Interactive(tok, v.Row().Background(bg).Radius(9).PadX(10).PadY(8).Gap(8).Items(v.Center).Hit(v.ID(), item.Label)).Focus(v.Look{}.Ring(2, tok.Accent.WithAlpha(0.45)))
				if !active {
					row = row.Hover(v.Look{}.Background(tok.Hover))
				}
				row.Children(func() {
					v.Icon(item.Icon).Size(14, 14).Color(fg)
					t := v.Text(item.Label).FontSize(12.5).Color(fg)
					if active {
						t.Weight(gfx.WeightSemibold)
					}
				})
				if row.Clicked() {
					st.Category = item.Key
				}
			}
		})

		v.Row().Width(1).FillHeight().Background(tok.BorderSub)

		// Right form surface (pinned header + scrollable body keeps Save visible and separates clipped scroll lines from top tabs).
		v.Column().Grow(1).FillHeight().Children(func() {
			v.Column().FillWidth().PadSides(18, 32, 0, 32).Children(func() {
				v.Column().MaxWidth(760).FillWidth().Gap(8).PadBottom(12).Children(func() {
					v.Row().Items(v.Center).Children(func() {
						v.Text(settingsCategoryTitle(st.Category)).FontSize(21).Weight(gfx.WeightSemibold).Color(tok.Text).Grow(1)
						if st.Category == "general" || st.Category == "models" || st.Category == "build" {
							if v.Button("保存配置").Icon(IconCheck).Small().Primary().Clicked() && act.OnSaveConfig != nil {
								act.OnSaveConfig()
							}
						}
					})
					if strings.TrimSpace(st.SaveStatus) != "" {
						v.Text(st.SaveStatus).FontSize(12).Color(tok.Green)
					}
					v.Row().Height(1).FillWidth().Background(tok.BorderSub)
				})
			})
			v.Scroll().Grow(1).FillWidth().Children(func() {
				v.Column().PadX(32).PadY(16).Gap(12).MaxWidth(760).Children(func() {

					switch st.Category {
					case "models":
						v.Text("从本机配置快捷导入").FontSize(12).Color(tok.TextMuted)
						if len(st.MagpieSources) > 0 {
							settingRow(tok, "已发现的模型配置", "点击一键填入下方端点与密钥", func() {
								v.Column().Gap(6).Items(v.End).Children(func() {
									for i, src := range st.MagpieSources {
										idx := i
										v.KeyInt(i)
										btn := v.Button(TruncateLabel(src.Name, 26)).Small().Outline().Shrink(0)
										btn = Interactive(tok, btn)
										if btn.Clicked() && act.OnApplyMagpie != nil {
											act.OnApplyMagpie(idx)
										}
									}
								})
							})
						} else {
							settingRow(tok, "已发现的模型配置", "未检测到本机快捷配置", func() {
								v.Text("请直接在下方填写接口与模型").FontSize(12).Color(tok.TextMuted)
							})
						}

						v.Text("对话与推理模型").FontSize(12).Bold().Color(tok.TextMuted)
						settingRow(tok, "接口地址", "OpenAI 兼容接口地址", func() {
							v.TextField(&st.ChatBaseURL, "", "https://api.openai.com/v1").Width(300)
						})
						settingRow(tok, "API 密钥", "独立保存在本地密钥文件", func() {
							v.TextField(&st.ChatAPIKey, "", "留空保持现有凭据").Width(300)
						})
						settingRow(tok, "主力模型", "用于知识编译与深度问答", func() {
							v.TextField(&st.ChatModel, "", "gpt-4o / deepseek-v4-pro").Width(300)
						})
						settingRow(tok, "快速模型", "用于快速抽取与轻任务", func() {
							v.TextField(&st.FastModel, "", "留空复用主力模型").Width(300)
						})
						settingRow(tok, "独立审计模型", "可选，留空沿用主力模型", func() {
							v.TextField(&st.AuditModel, "", "留空沿用主力模型").Width(300)
						})
						settingRow(tok, "缓存与采样温度", "减少重复请求与费用", func() {
							v.Switch(&st.CacheEnabled, "启用本地响应缓存（节省重复费用）")
						})

					case "build":
						st.DefaultMode = NormalizeBuildMode(st.DefaultMode)
						settingRow(tok, "默认整理深度", "书库 AI 整理的默认方式", func() {
							v.Choice(&st.DefaultMode, []string{"inspect", "full", "deep"}, BuildModeLabel)
						})
						settingRow(tok, "单节切分长度上限", "长章节切分时的最大字符数", func() {
							v.TextField(&st.MaxPageTokens, "", "4500").Width(240)
						})
						settingRow(tok, "单次整理预算上限（美元）", "超过上限时自动停止整理", func() {
							v.TextField(&st.BudgetUSD, "", "2.00").Width(240)
						})
						settingRow(tok, "校对与维护", "引文复核、索引重建与一致性检查", func() {
							if v.Button("打开校对与维护").Small().Outline().Clicked() && act.OnOpenHealth != nil {
								act.OnOpenHealth()
							}
						})

					case "schema":
						renderSettingsSchema(tok, st, act)

					case "plugins":
						renderSettingsPlugins(tok, st, act)

					case "outputs":
						settingRow(tok, "导出目标目录", "默认导出路径", func() {
							v.TextField(&st.ExportDir, "", "<书库>/export").Mono().Width(300)
						})
						settingRow(tok, "导出格式操作", "一键导出知识库", func() {
							v.Row().Gap(8).Children(func() {
								if v.Button("导出为 Obsidian 笔记库").Small().Clicked() && act.OnExportObsidian != nil {
									act.OnExportObsidian()
								}
								if v.Button("导出为离线网页").Small().Outline().Clicked() && act.OnExportHTML != nil {
									act.OnExportHTML()
								}
							})
						})
						if strings.TrimSpace(st.ExportStatus) != "" {
							v.Row().Gap(8).Items(v.Center).Children(func() {
								v.Text(strings.TrimSpace(st.ExportStatus)).FontSize(12).Color(tok.Green).Grow(1).Ellipsis()
								if strings.TrimSpace(st.ExportLastPath) != "" && act.OnRevealPath != nil {
									if v.Button("打开目录").XSmall().Outline().Clicked() {
										act.OnRevealPath(st.ExportLastPath)
									}
								}
							})
						}

					case "api":
						v.Column().Background(tok.CardAlt).Border(1, tok.Border).Radius(8).Pad(14).Gap(6).Children(func() {
							v.Text("CLI 与本地 MCP 服务等价命令").FontSize(13).Bold().Color(tok.Text)
							v.Wrap("• ardea build --mode preview\n• ardea query \"跨书核心概念对比\"\n• ardea lint\n• ardea export obsidian ./vault").FontSize(12).Mono().Color(tok.TextMuted)
						})

					default: // "general"
						verText := orDefault(st.AppDisplayVersion, "dev")
						if st.AppVersion != "" && st.AppVersion != "0.0.0" {
							verText = fmt.Sprintf("%s (%s)", verText, st.AppVersion)
						}
						// About Ardea + in-app update card.
						v.Row().Background(tok.Paper).Border(1, tok.BorderSub).Radius(16).Pad(18).Shadow(gfx.ShadowSM).Gap(14).Items(v.Center).Children(func() {
							v.Image(BrandBitmap()).Size(40, 40).Radius(9)
							v.Column().Gap(3).Grow(1).Children(func() {
								v.Row().Gap(8).Items(v.Center).Children(func() {
									v.Text("Ardea Desktop").FontSize(14.5).Bold().Color(tok.Text)
									Pill(verText, tok.AccentSoft, tok.AccentText)
									if st.UpdateSourceLabel != "" {
										Pill("更新源: "+st.UpdateSourceLabel, tok.CardAlt, tok.TextMuted)
									}
								})
								v.Text(orDefault(st.UpdateMessage, "检查并安装应用更新")).FontSize(12).Color(tok.TextMuted)
								if st.UpdateStatus == "available" && st.UpdateAssetName != "" {
									detail := st.UpdateAssetName
									if st.UpdateAssetSize > 0 {
										detail += " · " + humanByteSize(st.UpdateAssetSize)
									}
									v.Text(detail).FontSize(11).Mono().Color(tok.TextMuted)
								}
								if st.UpdateStatus == "downloading" {
									v.Progress(st.UpdateProgress).Width(220)
								}
							})
							v.Row().Gap(8).Items(v.Center).Children(func() {
								checking := st.UpdateStatus == "checking" || st.UpdateStatus == "downloading" || st.UpdateStatus == "installing"
								if v.Button("检查更新").Small().Outline().Disabled(checking).Clicked() && act.OnCheckUpdates != nil {
									act.OnCheckUpdates()
								}
								if st.UpdateStatus == "available" {
									if st.UpdateNotesURL != "" && v.Button("更新日志").Small().Outline().Clicked() && act.OnOpenUpdateNotes != nil {
										act.OnOpenUpdateNotes()
									}
									if v.Button("跳过此版本").Small().Outline().Clicked() && act.OnSkipUpdate != nil {
										act.OnSkipUpdate()
									}
									if v.Button("安装 "+st.UpdateLatest).Small().Clicked() && act.OnInstallUpdate != nil {
										act.OnInstallUpdate()
									}
								}
								if st.UpdateStatus == "downloading" {
									if v.Button("取消下载").Small().Outline().Clicked() && act.OnCancelUpdateDownload != nil {
										act.OnCancelUpdateDownload()
									}
								}
							})
						})
						settingRow(tok, "启动自动检查更新", "启动时从更新源检查签名发布（默认开启）", func() {
							if v.Switch(&st.AutoCheckUpdates, "").Changed() && act.OnSetAutoCheckUpdates != nil {
								act.OnSetAutoCheckUpdates(st.AutoCheckUpdates)
							}
						})
						settingRow(tok, "更新源", "优先 CNB 镜像，失败时自动回退 GitHub", func() {
							if v.Choice(&st.UpdateSource, []string{"auto", "cnb", "github"}, func(s string) string {
								switch s {
								case "cnb":
									return "CNB"
								case "github":
									return "GitHub"
								default:
									return "自动"
								}
							}).Changed() && act.OnSetUpdateSource != nil {
								act.OnSetUpdateSource(st.UpdateSource)
							}
						})

						settingRow(tok, "新手引导", "重新浏览书房初始化与使用介绍", func() {
							if v.Button("重新打开新手向导").Small().Outline().Clicked() && act.OnOpenOnboarding != nil {
								act.OnOpenOnboarding()
							}
						})
						settingRow(tok, "深色护眼主题", "适合夜间与低光环境长时间精读", func() {
							if v.Switch(&st.DarkMode, "").Changed() && act.OnThemeOrLayoutChanged != nil {
								act.OnThemeOrLayoutChanged()
							}
						})
						settingRow(tok, "界面排版密度", "调整工作台行高、内边距与控件紧凑度", func() {
							if v.Choice(&st.Density, []string{"comfortable", "compact"}, func(d string) string {
								if d == "compact" {
									return "紧凑"
								}
								return "舒适"
							}).Changed() && act.OnThemeOrLayoutChanged != nil {
								act.OnThemeOrLayoutChanged()
							}
						})
						settingRow(tok, fmt.Sprintf("正文字号 (%.0f px)", st.FontSize.Value), "全局阅读与工作台基准字号", func() {
							if v.Slider(&st.FontSize).Range(11, 16).Step(1).Width(220).Changed() && act.OnThemeOrLayoutChanged != nil {
								act.OnThemeOrLayoutChanged()
							}
						})
						settingRow(tok, "界面字体", "侧栏、标签与按钮文字", func() {
							if fontSelect(&st.UIFont, UIFontOptions()) && act.OnThemeOrLayoutChanged != nil {
								act.OnThemeOrLayoutChanged()
							}
						})
						settingRow(tok, "阅读与 Wiki 字体", "Wiki / 原典 / 问答正文", func() {
							if fontSelect(&st.ReadingFont, ReadingFontOptions()) && act.OnThemeOrLayoutChanged != nil {
								act.OnThemeOrLayoutChanged()
							}
						})
						settingRow(tok, "代码与等宽字体", "Markdown 代码块 / 源码编辑", func() {
							if fontSelect(&st.MonoFont, MonoFontOptions()) && act.OnThemeOrLayoutChanged != nil {
								act.OnThemeOrLayoutChanged()
							}
						})
						RenderMarkdownBlock(tok, &st.FontPreview, "字体预览", fontPreviewMD, MarkdownBlockOpts{})
						settingRow(tok, "当前书库目录", truncatePathMiddle(st.LibraryDir, 42), func() {
							v.Row().Gap(6).Items(v.Center).Children(func() {
								if v.Button("打开其他目录…").Small().Outline().Clicked() && act.OnSwitchLibrary != nil {
									act.OnSwitchLibrary()
								}
								if v.Button("新建书库…").Small().Ghost().Clicked() {
									st.ShowNewLib = !st.ShowNewLib
								}
							})
						})
						if len(st.RecentLibraries) > 1 {
							settingRow(tok, "最近书库", "切换物理隔离书库（高级用法）", func() {
								v.Flow().Gap(6).Children(func() {
									for i, libOpt := range st.RecentLibraries {
										opt := libOpt
										v.Key("recent-lib:" + strconv.Itoa(i))
										btn := v.Button(TruncateLabel(orDefault(opt.Name, opt.Dir), 22)).XSmall()
										if opt.Active {
											btn = btn.Secondary()
										} else {
											btn = btn.Outline()
										}
										if btn.Clicked() && !opt.Active && act.OnSelectLibrary != nil {
											act.OnSelectLibrary(opt.Dir)
										}
									}
								})
							})
						}
						if st.ShowNewLib {
							v.Column().Background(tok.Surface).Border(1, tok.Border).Radius(8).PadX(12).PadY(10).Gap(8).Children(func() {
								v.Text("新建独立书库").FontSize(12).Bold().Color(tok.Text)
								v.Row().Gap(8).Items(v.Center).Children(func() {
									v.TextField(&st.NewLibName, "", "书库名称（如：哲学与科学史）").Grow(1)
									v.TextField(&st.NewLibDir, "", "目录路径（留空则自动选择）").Grow(1)
								})
								v.Row().Gap(8).Items(v.Center).Children(func() {
									v.Spacer()
									if v.Button("取消").Small().Ghost().Clicked() {
										st.ShowNewLib = false
										st.NewLibName = ""
										st.NewLibDir = ""
									}
									if v.Button("创建并切换").Small().Clicked() && act.OnCreateLibrary != nil {
										act.OnCreateLibrary(st.NewLibName, st.NewLibDir)
									}
								})
							})
						}

						// Cross-platform keyboard shortcuts reference.
						v.Column().Background(tok.CardAlt).Border(1, tok.BorderSub).Radius(10).Pad(14).Gap(8).Children(func() {
							v.Text("常用快捷键（已按当前系统自动适配）").FontSize(13).Bold().Color(tok.Text)
							for _, sc := range AllShortcuts() {
								v.Key("sc:" + sc.Label)
								v.Row().PadY(3).Items(v.Center).Children(func() {
									v.Text(sc.Label).FontSize(12).Color(tok.TextMuted).Grow(1)
									Keycap(tok, ShortcutHint(sc.Action))
								})
							}
						})
					}
				})
			})
		})
	})
}

const fontPreviewMD = "## 字体预览 Typography\n\n知识不是堆叠，而是**相互链接**的网络。The quick brown fox jumps over the lazy dog — *Classical* reading.\n\n> 引用示例：真正的阅读是与原典对话。\n\n行内代码 `ardea build --mode preview`。\n"

func fontSelect(val *string, opts []FontOption) bool {
	keys := make([]string, len(opts))
	for i, o := range opts {
		keys[i] = o.Key
	}
	found := false
	for _, k := range keys {
		if k == *val {
			found = true
		}
	}
	if !found && len(keys) > 0 {
		keys = append(keys, *val)
		opts = append(opts, FontOption{Key: *val, Label: *val})
	}
	return v.Select(val, keys, func(k string) string {
		for _, o := range opts {
			if o.Key == k {
				return o.Label
			}
		}
		return k
	}).Width(300).Changed()
}

func renderSettingsSchema(tok Tokens, st *SettingsViewState, act SettingsActions) {
	if st.SchemaSubTab == "" {
		st.SchemaSubTab = "page_types"
	}

	v.Row().Gap(8).Items(v.Center).Children(func() {
		v.Row().Background(tok.CardAlt).Border(1, tok.Border).Radius(7).Pad(2).Gap(2).Children(func() {
			if segBtn(tok, "页面类型 (TOML)", st.SchemaSubTab == "page_types") {
				st.SchemaSubTab = "page_types"
			}
			if segBtn(tok, "提示词模板 (Prompts)", st.SchemaSubTab == "prompts") {
				st.SchemaSubTab = "prompts"
			}
			if segBtn(tok, "全局规则 (wiki.toml)", st.SchemaSubTab == "wiki_rules") {
				st.SchemaSubTab = "wiki_rules"
			}
		})
		v.Spacer()
		if strings.TrimSpace(st.SchemaStatus) != "" {
			v.Text(st.SchemaStatus).FontSize(11.5).Color(tok.Green)
		}
	})

	switch st.SchemaSubTab {
	case "prompts":
		if st.SelectedPrompt == "" && len(st.PromptNames) > 0 {
			st.SelectedPrompt = st.PromptNames[0]
			st.EditPromptBody = st.PromptBodies[st.SelectedPrompt]
		}
		v.Row().Gap(14).FillWidth().Items(v.Start).Children(func() {
			v.Column().Width(180).Shrink(0).Background(tok.Surface).Border(1, tok.BorderSub).Radius(8).Pad(8).Gap(3).Children(func() {
				v.Text("提示词文件").FontSize(11.5).Bold().Color(tok.TextMuted).PadX(4).PadY(2)
				if len(st.PromptNames) == 0 {
					v.Text("暂无模板文件").FontSize(12).Color(tok.TextFaint).Pad(4)
				}
				for i, name := range st.PromptNames {
					pName := name
					selected := pName == st.SelectedPrompt
					bg, fg := tok.Surface, tok.TextMuted
					if selected {
						bg, fg = tok.Active, tok.Text
					}
					v.Key("pm:" + pName + ":" + strconv.Itoa(i))
					row := v.Row().Background(bg).Radius(6).PadX(8).PadY(6).Hit(v.ID(), pName).Children(func() {
						lbl := v.Text(pName).FontSize(12).Mono().Color(fg)
						if selected {
							lbl.Bold()
						}
					})
					if row.Clicked() {
						st.SelectedPrompt = pName
						st.EditPromptBody = st.PromptBodies[pName]
					}
				}
			})

			v.Column().Grow(1).Width(0).Gap(8).Children(func() {
				v.Row().Gap(8).Items(v.Center).Children(func() {
					v.Text(orDefault(st.SelectedPrompt, "选择左侧提示词模板")).FontSize(13).Bold().Mono().Color(tok.Text).Grow(1)
					if st.SelectedPrompt != "" {
						if v.Button("恢复默认").Small().Ghost().Clicked() && act.OnResetPrompt != nil {
							act.OnResetPrompt(st.SelectedPrompt)
						}
						if v.Button("保存提示词").Icon(IconCheck).Small().Clicked() && act.OnSavePrompt != nil {
							act.OnSavePrompt(st.SelectedPrompt, st.EditPromptBody)
						}
					}
				})
				if st.SelectedPrompt != "" {
					v.TextArea(&st.EditPromptBody, "提示词模板", "编辑提示词正文...").Mono().MonoFace(tok.MonoFace).Height(380).FillWidth()
				}
			})
		})

	case "wiki_rules":
		v.Column().Background(tok.Surface).Border(1, tok.BorderSub).Radius(10).Pad(16).Gap(4).Children(func() {
			settingRow(tok, "观点强制附带原典引文", "保证每条提炼观点都可回溯至原书段落", func() {
				v.Switch(&st.WikiRequireAnchor, "")
			})
			settingRow(tok, "单页最大条目卡片上限", "超过上限时自动拆分主题页避免有损压缩", func() {
				v.TextField(&st.WikiMaxCards, "", "24").Width(140)
			})
			settingRow(tok, "证据可信度标签（逗号分隔）", "用于区分原文明示、跨书归纳与库中空白", func() {
				v.TextField(&st.WikiEpistemicLabels, "", "原文明示, 跨书归纳, 库中空白").Width(320)
			})
			settingRow(tok, "作者立场标签（逗号分隔）", "用于标示支持、反驳、转述等态度类型", func() {
				v.TextField(&st.WikiStanceValues, "", "endorse, report, refute, ironic, uncertain").Width(320)
			})
			v.Row().PadTop(10).Gap(8).Children(func() {
				v.Spacer()
				if v.Button("恢复默认规则").Small().Ghost().Clicked() && act.OnResetWikiRules != nil {
					act.OnResetWikiRules()
				}
				if v.Button("保存 wiki.toml").Icon(IconCheck).Small().Clicked() && act.OnSaveWikiRules != nil {
					maxCards, err := strconv.Atoi(strings.TrimSpace(st.WikiMaxCards))
					if err != nil || maxCards <= 0 {
						maxCards = 24
					}
					act.OnSaveWikiRules(model.SchemaWikiConfig{
						Version:              1,
						RequireAnchorInClaim: st.WikiRequireAnchor,
						MaxCardsPerPage:      maxCards,
						EpistemicLabels:      splitCSVTokens(st.WikiEpistemicLabels),
						StanceValues:         splitCSVTokens(st.WikiStanceValues),
						PinnedPages:          append([]string(nil), st.WikiPinnedPages...),
					})
				}
			})
		})

	default: // "page_types"
		if st.SelectedPageType == "" && !st.NewPageTypeMode && len(st.PageTypes) > 0 {
			loadPTIntoEditor(st, st.PageTypes[0])
		}
		v.Row().Gap(14).FillWidth().Items(v.Start).Children(func() {
			v.Column().Width(180).Shrink(0).Background(tok.Surface).Border(1, tok.BorderSub).Radius(8).Pad(8).Gap(4).Children(func() {
				v.Row().Items(v.Center).PadX(4).Children(func() {
					v.Text("Wiki 类型").FontSize(11.5).Bold().Color(tok.TextMuted).Grow(1)
					if v.Button("+ 新增").XSmall().Ghost().Clicked() {
						st.NewPageTypeMode = true
						st.SelectedPageType = ""
						st.EditPTType = ""
						st.EditPTDirectory = ""
						st.EditPTTitlePrefix = ""
						st.EditPTDescription = ""
						st.EditPTSections = "核心定义, 跨书对比, 库中空白"
						st.EditPTPromptFile = "s4_compile.md"
					}
				})
				for i, pt := range st.PageTypes {
					p := pt
					selected := !st.NewPageTypeMode && st.SelectedPageType == p.Type
					bg, fg := tok.Surface, tok.TextMuted
					if selected {
						bg, fg = tok.Active, tok.Text
					}
					v.Key("pt:" + p.Type + ":" + strconv.Itoa(i))
					row := v.Row().Background(bg).Radius(6).PadX(8).PadY(6).Gap(6).Items(v.Center).Hit(v.ID(), p.Type).Children(func() {
						_, dotFg := WikiTypeBadgeColors(tok, p.Type)
						StatusDot(dotFg)
						lbl := v.Text(p.Type).FontSize(12).Color(fg).Grow(1)
						if selected {
							lbl.Bold()
						}
						v.Text(WikiTypeLabel(p.Type)).FontSize(10.5).Color(tok.TextFaint)
					})
					if row.Clicked() {
						st.NewPageTypeMode = false
						loadPTIntoEditor(st, p)
					}
				}
			})

			v.Column().Grow(1).Width(0).Background(tok.Surface).Border(1, tok.BorderSub).Radius(10).Pad(14).Gap(8).Children(func() {
				title := "编辑类型：" + st.SelectedPageType
				if st.NewPageTypeMode {
					title = "新建页面类型"
				}
				v.Row().Items(v.Center).Gap(6).Children(func() {
					v.Text(title).FontSize(13.5).Bold().Color(tok.Text).Grow(1)
					if !st.NewPageTypeMode && st.SelectedPageType != "" {
						if v.Button("恢复默认").XSmall().Ghost().Clicked() && act.OnResetPageType != nil {
							act.OnResetPageType(st.SelectedPageType)
						}
						if v.Button("删除").XSmall().DangerOutline().Clicked() && act.OnDeletePageType != nil {
							act.OnDeletePageType(st.SelectedPageType)
						}
					}
				})
				v.Row().Gap(8).Children(func() {
					v.Column().Grow(1).Width(0).Gap(3).Children(func() {
						v.Text("类型标识 (slug)").FontSize(11).Color(tok.TextMuted)
						v.TextField(&st.EditPTType, "类型标识", "concept / method...").Mono().FillWidth()
					})
					v.Column().Grow(1).Width(0).Gap(3).Children(func() {
						v.Text("目录名").FontSize(11).Color(tok.TextMuted)
						v.TextField(&st.EditPTDirectory, "目录名", "concepts").Mono().FillWidth()
					})
				})
				v.Row().Gap(8).Children(func() {
					v.Column().Grow(1).Width(0).Gap(3).Children(func() {
						v.Text("标题前缀").FontSize(11).Color(tok.TextMuted)
						v.TextField(&st.EditPTTitlePrefix, "标题前缀", "可选，如 人物：").FillWidth()
					})
					v.Column().Grow(1).Width(0).Gap(3).Children(func() {
						v.Text("编译提示词文件").FontSize(11).Color(tok.TextMuted)
						v.TextField(&st.EditPTPromptFile, "提示词文件", "s4_compile.md").Mono().FillWidth()
					})
				})
				v.Text("类型说明").FontSize(11).Color(tok.TextMuted)
				v.TextField(&st.EditPTDescription, "类型说明", "用于指导编译阶段归类的描述...").FillWidth()
				v.Text("标准章节结构 (逗号或换行分隔)").FontSize(11).Color(tok.TextMuted)
				v.TextArea(&st.EditPTSections, "章节结构", "核心界定, 跨书对比, 库中空白").Height(64).FillWidth()

				v.Row().PadTop(4).Children(func() {
					v.Spacer()
					if v.Button("保存页面类型").Icon(IconCheck).Small().Clicked() && act.OnSavePageType != nil {
						act.OnSavePageType(model.PageTypeSchema{
							Type:        strings.TrimSpace(st.EditPTType),
							Directory:   strings.TrimSpace(st.EditPTDirectory),
							TitlePrefix: strings.TrimSpace(st.EditPTTitlePrefix),
							Description: strings.TrimSpace(st.EditPTDescription),
							Sections:    splitCSVTokens(st.EditPTSections),
							PromptFile:  strings.TrimSpace(st.EditPTPromptFile),
						})
					}
				})
			})
		})
	}
}

func loadPTIntoEditor(st *SettingsViewState, p model.PageTypeSchema) {
	st.SelectedPageType = p.Type
	st.EditPTType = p.Type
	st.EditPTDirectory = p.Directory
	st.EditPTTitlePrefix = p.TitlePrefix
	st.EditPTDescription = p.Description
	st.EditPTSections = strings.Join(p.Sections, ", ")
	st.EditPTPromptFile = p.PromptFile
}

func splitCSVTokens(raw string) []string {
	raw = strings.ReplaceAll(raw, "，", ",")
	raw = strings.ReplaceAll(raw, "\r\n", ",")
	raw = strings.ReplaceAll(raw, "\n", ",")
	parts := strings.Split(raw, ",")
	var out []string
	for _, p := range parts {
		if t := strings.TrimSpace(p); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func truncatePathMiddle(p string, maxRunes int) string {
	r := []rune(strings.TrimSpace(p))
	if len(r) <= maxRunes || maxRunes < 12 {
		return p
	}
	left := (maxRunes - 1) / 2
	right := maxRunes - 1 - left
	return string(r[:left]) + "…" + string(r[len(r)-right:])
}

func settingRow(tok Tokens, label, sub string, right func()) {
	v.Column().Children(func() {
		v.Row().PadY(10).Gap(16).Items(v.Center).Children(func() {
			v.Column().Gap(2).Grow(1).Shrink(1).Width(0).Children(func() {
				v.Text(label).FontSize(13).Bold().Color(tok.Text)
				v.Text(sub).FontSize(11).Color(tok.TextFaint)
			})
			v.Row().Shrink(0).Items(v.Center).Children(func() {
				right()
			})
		})
		v.Row().Height(1).FillWidth().Background(tok.BorderSub)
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

func renderSettingsPlugins(tok Tokens, st *SettingsViewState, act SettingsActions) {
	if st.PluginConfig != nil {
		renderPluginConfigPage(tok, st, act)
		return
	}
	// Top primary action: install a plugin package from a local file.
	v.Row().Gap(10).Items(v.Center).Children(func() {
		if v.Button("安装插件包…").Icon(IconDownload).Small().Clicked() && act.OnPickPluginPackage != nil {
			act.OnPickPluginPackage()
		}
		v.Text("安装更多格式解析或扫描文档文字识别能力").FontSize(11.5).Color(tok.TextMuted).Grow(1)
	})
	if msg := strings.TrimSpace(st.PluginStatusMsg); msg != "" {
		v.Wrap(msg).FontSize(12).Color(tok.TextMuted)
	}

	renderPluginInstallConfirm(tok, st, act)

	v.Text("已安装插件").FontSize(12).Bold().Color(tok.TextMuted)
	if len(st.Plugins) == 0 {
		v.Column().Background(tok.CardAlt).Border(1, tok.Border).Radius(8).Pad(12).Children(func() {
			v.Wrap("尚未安装解析插件。安装插件包后可用于扫描文档识别与更多格式解析。").FontSize(12).Color(tok.TextMuted)
		})
	} else {
		v.Column().Gap(8).Children(func() {
			for i := range st.Plugins {
				pl := &st.Plugins[i]
				renderPluginCard(tok, pl, act)
			}
		})
	}

	// Scene settings: natural-language choices for the current library only.
	v.Text("当前书库").FontSize(12).Bold().Color(tok.TextMuted)
	settingRow(tok, "遇到扫描文档（文字过少）时", "没有文字层的扫描型文档应如何处理", func() {
		if v.Choice(&st.ParserOCRFallback, []string{"off", "prompt", "auto"}, func(mode string) string {
			switch mode {
			case "off":
				return "保留原文件"
			case "auto":
				return "自动识别"
			default:
				return "每次询问"
			}
		}).Changed() && act.OnSaveScenePolicy != nil {
			act.OnSaveScenePolicy(sceneParsersConfig(st))
		}
	})
	ocrKeys, ocrLabels := sceneChoiceSet(st.Plugins, st.ParserOCRParser, "请选择识别插件", false, func(p PluginInfo) bool {
		return pluginSupportsExt(p, ".pdf") && pluginHasCapability(p, "ocr")
	})
	settingRow(tok, "扫描文档识别插件", "用于把扫描页转换为可检索文字", func() {
		if len(ocrKeys) <= 1 && strings.TrimSpace(st.ParserOCRParser) == "" {
			v.Text("尚未安装可用的识别插件").FontSize(12).Color(tok.TextMuted)
			return
		}
		next := st.ParserOCRParser
		if v.Select(&next, ocrKeys, func(k string) string {
			return ocrLabels[k]
		}).Width(220).Changed() && next != st.ParserOCRParser {
			st.ParserOCRParser = next
			if act.OnSaveScenePolicy != nil {
				act.OnSaveScenePolicy(sceneParsersConfig(st))
			}
		}
	})
	if strings.EqualFold(strings.TrimSpace(st.ParserOCRFallback), "auto") && strings.TrimSpace(st.ParserOCRParser) == "" {
		v.Wrap("选择「自动识别」后，请先选定用于识别扫描文档的插件。").FontSize(11.5).Color(tok.WarnFg)
	}

	docxCurrent := parserRouteValue(st.ParserByExt, ".docx", true)
	docxKeys, docxLabels := sceneChoiceSet(st.Plugins, docxCurrent, "使用内置解析", true, func(p PluginInfo) bool {
		return pluginSupportsExt(p, ".docx")
	})
	settingRow(tok, "Word 文档 (.docx) 解析方式", "选择解析 Word 文档的内置引擎或插件", func() {
		next := docxCurrent
		if len(docxKeys) <= 1 && docxCurrent == "" {
			v.Text("使用内置解析").FontSize(12).Color(tok.TextMuted)
			return
		}
		if v.Select(&next, docxKeys, func(k string) string {
			return docxLabels[k]
		}).Width(220).Changed() && next != docxCurrent {
			st.ParserByExt = setParserRouteValue(st.ParserByExt, ".docx", next, true)
			if act.OnSaveScenePolicy != nil {
				act.OnSaveScenePolicy(sceneParsersConfig(st))
			}
		}
	})

	pdfCurrent := parserRouteValue(st.ParserByProfile, "academic", false)
	pdfKeys, pdfLabels := sceneChoiceSet(st.Plugins, pdfCurrent, "使用内置解析", true, func(p PluginInfo) bool {
		return pluginSupportsExt(p, ".pdf")
	})
	settingRow(tok, "学术 PDF 解析方式", "选择解析学术类 PDF 书籍的引擎", func() {
		next := pdfCurrent
		if len(pdfKeys) <= 1 && pdfCurrent == "" {
			v.Text("使用内置解析").FontSize(12).Color(tok.TextMuted)
			return
		}
		if v.Select(&next, pdfKeys, func(k string) string {
			return pdfLabels[k]
		}).Width(220).Changed() && next != pdfCurrent {
			st.ParserByProfile = setParserRouteValue(st.ParserByProfile, "academic", next, false)
			if act.OnSaveScenePolicy != nil {
				act.OnSaveScenePolicy(sceneParsersConfig(st))
			}
		}
	})

	if gp := st.PluginGrantPrompt; gp != nil {
		v.Key("plugin-grant-prompt")
		v.Column().Background(tok.WarnBg).Border(1, tok.WarnFg).Radius(8).PadX(12).PadY(10).Gap(6).Children(func() {
			v.Wrap(gp.Message).FontSize(12.5).Bold().Color(tok.WarnFg)
			if gp.PluginName != "" {
				v.Wrap("插件：" + gp.PluginName).FontSize(11.5).Color(tok.WarnFg)
			}
			if gp.LibraryName != "" {
				v.Wrap("当前书库：" + gp.LibraryName).FontSize(11.5).Color(tok.WarnFg)
			}
			if gp.Trigger != "" {
				v.Wrap("触发范围：" + gp.Trigger).FontSize(11.5).Color(tok.WarnFg)
			}
			if gp.Processing != "" {
				v.Wrap("处理方式：" + pluginProcessingLabel(gp.Processing)).FontSize(11.5).Color(tok.WarnFg)
			}
			if len(gp.ActiveEndpoints) > 0 {
				v.Wrap("目标地址：" + strings.Join(gp.ActiveEndpoints, "、")).FontSize(11.5).Mono().Color(tok.WarnFg)
			}
			if gp.HasInsecureHTTP {
				v.Wrap("安全警告：目标地址使用未加密的 http:// 连接，文档内容可能被明文传输。").FontSize(11.5).Color(tok.DangerFg)
			}
			if gp.Processing == "remote_service" || gp.HasInsecureHTTP {
				v.Wrap("隐私与费用提醒：文档内容将发送至上述外部服务，可能产生费用；请确认你信任该服务并了解其隐私政策。").FontSize(11.5).Color(tok.WarnFg)
			} else {
				v.Wrap("仅对当前书库生效，其他书库仍需单独确认。").FontSize(11.5).Color(tok.WarnFg)
			}
			v.Row().Gap(8).Children(func() {
				if v.Button("确认授权并保存").Icon(IconCheck).Small().Clicked() && act.OnConfirmPluginGrant != nil {
					act.OnConfirmPluginGrant()
				}
				if v.Button("取消").Small().Ghost().Clicked() && act.OnCancelPluginGrant != nil {
					act.OnCancelPluginGrant()
				}
			})
		})
	}

	// Advanced developer access stays collapsed by default.
	v.Row().Height(1).FillWidth().Background(tok.BorderSub)
	v.Key("dev-plugins-toggle")
	toggle := v.Row().PadY(6).Gap(6).Items(v.Center).Hit(v.ID(), "开发者与高级接入").Children(func() {
		arrow := "▸"
		if st.ShowDevPlugins {
			arrow = "▾"
		}
		v.Text(arrow).FontSize(12).Color(tok.TextMuted)
		v.Text("开发者与高级接入").FontSize(12).Bold().Color(tok.TextMuted)
	})
	if toggle.Clicked() {
		st.ShowDevPlugins = !st.ShowDevPlugins
	}
	if st.ShowDevPlugins {
		renderPluginsDevDrawer(tok, st, act)
	}
}

func renderPluginInstallConfirm(tok Tokens, st *SettingsViewState, act SettingsActions) {
	pv := st.PluginInstall
	if pv == nil {
		return
	}
	v.Key("plugin-install-confirm")
	v.Column().Background(tok.Card).Border(1, tok.Accent).Radius(10).PadX(14).PadY(12).Gap(8).Children(func() {
		v.Row().Gap(8).Items(v.Center).Children(func() {
			title := strings.TrimSpace(pv.Name)
			if title == "" {
				title = pv.ID
			}
			v.Text("确认安装插件：" + title).FontSize(13.5).Bold().Color(tok.Text).Grow(1)
			kind := "新插件"
			if pv.Upgrade {
				kind = "升级插件"
			} else if pv.Conflict {
				kind = "替换已有插件"
			}
			Pill(kind, tok.AccentSoft, tok.AccentText)
		})
		version := strings.TrimSpace(pv.Version)
		if version == "" {
			version = "未标注版本"
		}
		meta := "版本 " + version
		if strings.TrimSpace(pv.Author) != "" {
			meta += " · 作者 " + pv.Author
		}
		v.Text(meta).FontSize(12).Color(tok.TextMuted)
		if desc := strings.TrimSpace(pv.Description); desc != "" {
			v.Wrap(desc).FontSize(12.5).Color(tok.Text)
		}
		v.Flow().Gap(6).Children(func() {
			for _, ext := range pv.Extensions {
				Pill(friendlyPluginFormat(ext), tok.CardAlt, tok.TextMuted)
			}
			Pill(pluginProcessingLabel(pv.Processing), tok.AccentSoft, tok.AccentText)
			Pill("预计磁盘占用 "+humanByteSize(pv.TotalBytes), tok.CardAlt, tok.TextMuted)
		})
		if pv.Upgrade || pv.Conflict {
			oldVer := strings.TrimSpace(pv.OldVersion)
			if oldVer == "" {
				oldVer = "未标注版本"
			}
			newVer := strings.TrimSpace(pv.Version)
			if newVer == "" {
				newVer = "未标注版本"
			}
			change := fmt.Sprintf("版本 %s → %s", oldVer, newVer)
			if strings.TrimSpace(pv.OldDigest) != "" || strings.TrimSpace(pv.Digest) != "" {
				oldDig := shortDigest(pv.OldDigest)
				if oldDig == "" {
					oldDig = "—"
				}
				change += fmt.Sprintf("；摘要 %s → %s", oldDig, shortDigest(pv.Digest))
			}
			label := "升级变更："
			if !pv.Upgrade {
				label = "替换已有登记："
			}
			v.Wrap(label + change).FontSize(11.5).Color(tok.TextMuted)
		}
		v.Wrap("诚实提示：安装后将在本机运行第三方解析程序，请仅安装可信来源。").FontSize(12).Color(tok.WarnFg)
		if strings.EqualFold(strings.TrimSpace(pv.Processing), "remote_service") {
			v.Wrap("远端服务说明：经当前书库确认授权后可用于自动解析；每次目标地址变更后都需要重新确认。").FontSize(11.5).Color(tok.WarnFg)
		}
		if st.PluginInstallBusy {
			v.Text("正在安装插件包…").FontSize(11.5).Color(tok.TextMuted)
			v.Progress(0.5).Width(180)
		}
		if strings.TrimSpace(st.PluginInstallErr) != "" {
			v.Wrap(st.PluginInstallErr).FontSize(11.5).Color(tok.DangerFg)
		}
		v.Row().Gap(8).Children(func() {
			if v.Button("确认安装").Icon(IconCheck).Small().Disabled(st.PluginInstallBusy).Clicked() && act.OnConfirmPluginInstall != nil {
				act.OnConfirmPluginInstall()
			}
			if v.Button("取消").Small().Ghost().Disabled(st.PluginInstallBusy).Clicked() && act.OnCancelPluginInstall != nil {
				act.OnCancelPluginInstall()
			}
		})
	})
}

func renderPluginCard(tok Tokens, pl *PluginInfo, act SettingsActions) {
	v.Key("plugin-card:" + pl.ID)
	v.Column().Background(tok.Card).Border(1, tok.Border).Radius(8).PadX(12).PadY(10).Gap(6).Children(func() {
		v.Row().Gap(8).Items(v.Center).Children(func() {
			title := pluginDisplayName(*pl)
			v.Text(title).FontSize(13).Bold().Color(tok.Text).Shrink(1).Ellipsis()
			if ver := strings.TrimSpace(pl.Version); ver != "" {
				v.Text("版本 " + ver).FontSize(11).Color(tok.TextFaint).Shrink(0)
			}
			v.Spacer()
			if pl.HasSettings {
				if v.Button("配置").XSmall().Outline().Shrink(0).Clicked() && act.OnOpenPluginConfig != nil {
					act.OnOpenPluginConfig(pl.ID)
				}
			}
			if pl.Testing {
				if v.Button("取消测试").XSmall().Outline().Shrink(0).Clicked() && act.OnCancelPluginTest != nil {
					act.OnCancelPluginTest(pl.ID)
				}
			} else {
				if v.Button("测试").XSmall().Outline().Shrink(0).Clicked() && act.OnTestPlugin != nil {
					act.OnTestPlugin(pl.ID)
				}
			}
			toggleLabel := "停用"
			if !pl.Enabled {
				toggleLabel = "启用"
			}
			if v.Button(toggleLabel).XSmall().Outline().Shrink(0).Clicked() && act.OnSetPluginEnabled != nil {
				act.OnSetPluginEnabled(pl.ID, !pl.Enabled)
			}
			if v.Button("卸载").XSmall().Ghost().Shrink(0).Clicked() && act.OnUninstallPlugin != nil {
				act.OnUninstallPlugin(pl.ID, pl.PurgeData)
			}
		})
		desc := strings.TrimSpace(pl.Description)
		if desc == "" {
			desc = "本机外部解析插件"
		}
		v.Wrap(desc).FontSize(12).Color(tok.TextMuted)
		if len(pl.Extensions) > 0 {
			v.Flow().Gap(6).Children(func() {
				for _, ext := range pl.Extensions {
					Pill(friendlyPluginFormat(ext), tok.CardAlt, tok.TextMuted)
				}
			})
		}
		v.Flow().Gap(6).Children(func() {
			if pl.Enabled {
				Pill("已启用", tok.DirectBg, tok.DirectFg)
			} else {
				Pill("已停用", tok.CardAlt, tok.TextMuted)
			}
			proc := strings.TrimSpace(pl.EffectiveProcessing)
			if proc == "" {
				proc = strings.TrimSpace(pl.Processing)
			}
			if proc != "" {
				Pill(pluginProcessingLabel(proc), tok.AccentSoft, tok.AccentText)
			}
			switch pl.ConfigStatus {
			case "incomplete":
				Pill("待配置", tok.WarnBg, tok.WarnFg)
			case "invalid":
				Pill("配置异常", tok.DangerBg, tok.DangerFg)
			}
			if pl.GrantStatus == "stale" {
				Pill("授权需重新确认", tok.WarnBg, tok.WarnFg)
			}
			switch {
			case pl.Testing:
				Pill("测试中…", tok.AccentSoft, tok.AccentText)
			case pl.TestStatus == "pass":
				Pill("测试通过", tok.DirectBg, tok.DirectFg)
			case pl.TestStatus == "warn":
				Pill("测试存在警告", tok.WarnBg, tok.WarnFg)
			case pl.TestStatus == "fail":
				Pill("测试失败", tok.DangerBg, tok.DangerFg)
			default:
				Pill("已安装，尚未测试", tok.CardAlt, tok.TextMuted)
			}
		})
		if proc := strings.TrimSpace(pl.EffectiveProcessing); proc == "remote_service" {
			v.Wrap("远端服务：经当前书库确认授权后可用于自动解析；每次目标地址变更后都需要重新确认。").FontSize(11).Color(tok.TextFaint)
		}
		if pl.Testing {
			v.Row().Gap(8).Items(v.Center).Children(func() {
				v.Progress(0.45).Width(160)
				v.Text("正在后台测试插件…").FontSize(11.5).Color(tok.TextMuted)
			})
		}
		for _, e := range pl.TestErrors {
			if strings.TrimSpace(e) == "" {
				continue
			}
			v.Wrap("• " + e).FontSize(11).Color(tok.DangerFg)
		}
		if pl.Source == "managed" {
			v.Checkbox(&pl.PurgeData, "同时清除缓存数据")
		}
	})
}

func renderPluginsDevDrawer(tok Tokens, st *SettingsViewState, act SettingsActions) {
	if len(st.PluginWarnings) > 0 {
		v.Column().Background(tok.DangerBg).Border(1, tok.DangerFg).Radius(8).PadX(12).PadY(10).Gap(4).Children(func() {
			v.Text("安全提示：旧版 [plugins.*] 配置已停用").FontSize(12.5).Bold().Color(tok.DangerFg)
			for _, w := range st.PluginWarnings {
				v.Wrap("• " + w).FontSize(11.5).Color(tok.DangerFg)
			}
			v.Wrap("外部解析器必须显式登记到本机 ~/.config/ardea/plugins.toml 并授权 allow_auto，ardea.toml 不再执行旧插件。").FontSize(11).Color(tok.DangerFg)
		})
	}

	v.Row().Gap(8).Items(v.Center).Children(func() {
		v.Text("本机已登记解析器 (plugins.toml)").FontSize(12).Bold().Color(tok.TextMuted).Grow(1)
		addLabel := "+ 登记外部解析器"
		if st.ShowAddPluginForm {
			addLabel = "收起登记表单"
		}
		if v.Button(addLabel).Small().Outline().Clicked() {
			st.ShowAddPluginForm = !st.ShowAddPluginForm
			if st.ShowAddPluginForm {
				if strings.TrimSpace(st.NewPluginExts) == "" {
					st.NewPluginExts = ".pdf"
				}
				if strings.TrimSpace(st.NewPluginTimeout) == "" {
					st.NewPluginTimeout = "1800"
				}
			}
		}
	})
	if strings.TrimSpace(st.PluginsConfigPath) != "" {
		v.Wrap("权限文件：" + st.PluginsConfigPath + "（仅本机生效，不随书库分享）").FontSize(11).Mono().Color(tok.TextFaint)
	}
	v.Wrap("协议：file-batch v1 · 开发与接入文档见 docs/guides/plugin-development.md；宿主自动追加 --request，环境变量白名单见 env_pass 字段。").FontSize(11).Color(tok.TextFaint)

	if st.ShowAddPluginForm {
		v.Key("add-plugin-form")
		v.Column().Background(tok.Surface).Border(1, tok.Accent).Radius(10).PadX(14).PadY(12).Gap(8).Children(func() {
			v.Text("登记本机外部解析器（写入 plugins.toml）").FontSize(12.5).Bold().Color(tok.Text)
			settingRow(tok, "解析器 ID", "小写字母/数字/-/_，不可用内置保留名", func() {
				v.TextField(&st.NewPluginID, "", "例如 mineru 或 docling").Mono().Width(240)
			})
			settingRow(tok, "可执行命令", "Python 解释器或可执行文件绝对路径", func() {
				v.TextField(&st.NewPluginCommand, "", "/path/to/venv/bin/python").Mono().Width(320)
			})
			settingRow(tok, "固定参数 (可选)", "空格分隔（或换行），宿主自动追加 --request", func() {
				v.TextField(&st.NewPluginArgs, "", "/path/to/parser.py").Mono().Width(320)
			})
			settingRow(tok, "支持扩展名", "逗号分隔", func() {
				v.TextField(&st.NewPluginExts, "", ".pdf, .docx").Mono().Width(240)
			})
			settingRow(tok, "能力标签 (可选)", "逗号分隔，如 ocr, layout", func() {
				v.TextField(&st.NewPluginCaps, "", "ocr, layout").Mono().Width(240)
			})
			settingRow(tok, "环境变量白名单", "按需透传（不继承 API Key，字段名 env_pass）", func() {
				v.TextField(&st.NewPluginEnvPass, "", "HF_HOME, TORCH_HOME").Mono().Width(240)
			})
			settingRow(tok, "超时 (秒)", "默认 1800 秒", func() {
				v.TextField(&st.NewPluginTimeout, "", "1800").Mono().Width(120)
			})
			v.Switch(&st.NewPluginAllowAuto, "允许在低文本 PDF 时自动触发 (allow_auto)")
			v.Row().Gap(8).Children(func() {
				if v.Button("保存并登记").Icon(IconCheck).Small().Clicked() && act.OnRegisterPlugin != nil {
					timeoutSec, _ := strconv.Atoi(strings.TrimSpace(st.NewPluginTimeout))
					act.OnRegisterPlugin(PluginRegisterInput{
						ID:           strings.TrimSpace(st.NewPluginID),
						Command:      strings.TrimSpace(st.NewPluginCommand),
						Args:         parsePluginArgs(st.NewPluginArgs),
						Extensions:   parseCSVList(st.NewPluginExts),
						Capabilities: parseCSVList(st.NewPluginCaps),
						EnvPass:      parseCSVList(st.NewPluginEnvPass),
						AllowAuto:    st.NewPluginAllowAuto,
						TimeoutSec:   timeoutSec,
					})
				}
				if v.Button("取消").Small().Ghost().Clicked() {
					st.ShowAddPluginForm = false
				}
			})
		})
	}

	if len(st.Plugins) == 0 {
		v.Column().Background(tok.CardAlt).Border(1, tok.Border).Radius(8).Pad(12).Children(func() {
			v.Wrap("未在本机 ~/.config/ardea/plugins.toml 登记外部解析器；当前仅使用内置解析器。").FontSize(12).Color(tok.TextMuted)
		})
	} else {
		v.Column().Gap(8).Children(func() {
			for i := range st.Plugins {
				pl := &st.Plugins[i]
				v.Key("dev-plugin:" + pl.ID)
				v.Column().Background(tok.Card).Border(1, tok.Border).Radius(8).PadX(12).PadY(10).Gap(5).Children(func() {
					v.Row().Gap(6).Items(v.Center).Children(func() {
						v.Text(pl.ID).FontSize(12.5).Bold().Color(tok.Text)
						if pl.AllowAuto {
							Pill("已授权 allow_auto", tok.DirectBg, tok.DirectFg)
						} else {
							Pill("未授权 allow_auto", tok.WarnBg, tok.WarnFg)
						}
						v.Spacer()
						if pl.TimeoutSec > 0 {
							v.Text(fmt.Sprintf("超时 %ds", pl.TimeoutSec)).FontSize(11).Color(tok.TextFaint)
						}
						toggleLbl := "允许自动触发"
						if pl.AllowAuto {
							toggleLbl = "撤销自动触发"
						}
						if v.Button(toggleLbl).XSmall().Outline().Clicked() && act.OnTogglePluginAuto != nil {
							act.OnTogglePluginAuto(pl.ID, !pl.AllowAuto)
						}
						if v.Button("移除").XSmall().Ghost().Clicked() && act.OnRemovePlugin != nil {
							act.OnRemovePlugin(pl.ID)
						}
					})
					cmdLine := strings.TrimSpace(pl.Command + " " + strings.Join(pl.Args, " "))
					v.Wrap("命令：" + orDefault(cmdLine, "（未配置）")).FontSize(11).Mono().Color(tok.TextMuted)
					v.Wrap("扩展名：" + orDefault(strings.Join(pl.Extensions, ", "), "—") + "  ·  能力：" + orDefault(strings.Join(pl.Capabilities, ", "), "—") + "  ·  env_pass=" + orDefault(strings.Join(pl.EnvPass, ", "), "—")).FontSize(11).Color(tok.TextMuted)
				})
			}
		})
	}

	v.Text("手工解析器策略（allow_auto / by_ext / by_profile 原始配置）").FontSize(12).Bold().Color(tok.TextMuted)
	settingRow(tok, "ocr_fallback", "低文本覆盖时的 OCR 兜底行为", func() {
		v.Choice(&st.ParserOCRFallback, []string{"prompt", "auto", "off"}, func(mode string) string {
			switch mode {
			case "auto":
				return "自动执行 (auto)"
			case "off":
				return "关闭 (off)"
			default:
				return "提示确认 (prompt)"
			}
		})
	})
	settingRow(tok, "ocr_parser", "OCR 兜底使用的解析器 ID", func() {
		v.TextField(&st.ParserOCRParser, "", "例如 docling").Mono().Width(220)
	})
	settingRow(tok, "by_ext", "按扩展名路由（.docx=docling, .pdf=docling）", func() {
		v.TextField(&st.ParserByExt, "", ".docx=docling, .pdf=docling").Mono().Width(320)
	})
	settingRow(tok, "by_profile", "按书籍画像路由（academic=docling）", func() {
		v.TextField(&st.ParserByProfile, "", "academic=docling, primary_source=docling").Mono().Width(320)
	})
	v.Row().Gap(8).Items(v.Center).Children(func() {
		if v.Button("保存解析器策略").Icon(IconCheck).Small().Clicked() && act.OnSaveParserPolicy != nil {
			fallback := strings.TrimSpace(st.ParserOCRFallback)
			if fallback == "" {
				fallback = "prompt"
			}
			act.OnSaveParserPolicy(model.ParsersConfig{
				OCRParser:   strings.TrimSpace(st.ParserOCRParser),
				OCRFallback: fallback,
				ByExt:       parseParserRouteMap(st.ParserByExt, true),
				ByProfile:   parseParserRouteMap(st.ParserByProfile, false),
			})
		}
		if v.Button("静态检查").Small().Outline().Clicked() && act.OnRunPluginDoctor != nil {
			act.OnRunPluginDoctor(false)
		}
		if v.Button("真实样本自检").Small().Outline().Clicked() && act.OnRunPluginDoctor != nil {
			act.OnRunPluginDoctor(true)
		}
	})
	if len(st.PluginDoctor) > 0 {
		v.Column().Background(tok.CardAlt).Border(1, tok.BorderSub).Radius(8).PadX(12).PadY(10).Gap(6).Children(func() {
			title := "静态检查结果"
			if st.PluginDoctorReal {
				title = "真实样本自检结果"
			}
			v.Text(title).FontSize(12).Bold().Color(tok.Text)
			for i, rep := range st.PluginDoctor {
				item := rep
				v.KeyInt(i)
				v.Column().Gap(3).Children(func() {
					v.Row().Gap(6).Items(v.Center).Children(func() {
						pill := "通过"
						bg, fg := tok.DirectBg, tok.DirectFg
						if !item.OK {
							pill, bg, fg = "失败", tok.DangerBg, tok.DangerFg
						}
						Pill(pill, bg, fg)
						v.Text(item.ID).FontSize(12).Bold().Color(tok.Text)
						if item.Ran {
							v.Text(fmt.Sprintf("数字样本 %v · 扫描件 %v", item.DigitalOK, item.ScanOK)).FontSize(11).Color(tok.TextMuted)
						}
					})
					if item.Executable != "" {
						v.Wrap("可执行文件：" + item.Executable).FontSize(11).Mono().Color(tok.TextFaint)
					}
					for _, e := range item.Errors {
						v.Wrap("• " + e).FontSize(11.5).Color(tok.DangerFg)
					}
				})
			}
		})
	}
}

func sceneParsersConfig(st *SettingsViewState) model.ParsersConfig {
	fallback := strings.TrimSpace(st.ParserOCRFallback)
	if fallback == "" {
		fallback = "prompt"
	}
	return model.ParsersConfig{
		OCRParser:   strings.TrimSpace(st.ParserOCRParser),
		OCRFallback: fallback,
		ByExt:       parseParserRouteMap(st.ParserByExt, true),
		ByProfile:   parseParserRouteMap(st.ParserByProfile, false),
	}
}

func pluginDisplayName(p PluginInfo) string {
	if name := strings.TrimSpace(p.Name); name != "" {
		return name
	}
	return p.ID
}

func normalizeDotExt(ext string) string {
	ext = strings.ToLower(strings.TrimSpace(ext))
	if ext == "" {
		return ""
	}
	if !strings.HasPrefix(ext, ".") {
		ext = "." + ext
	}
	return ext
}

func pluginSupportsExt(p PluginInfo, ext string) bool {
	want := normalizeDotExt(ext)
	for _, e := range p.Extensions {
		if normalizeDotExt(e) == want {
			return true
		}
	}
	return false
}

func pluginHasCapability(p PluginInfo, capability string) bool {
	want := strings.ToLower(strings.TrimSpace(capability))
	for _, c := range p.Capabilities {
		if strings.ToLower(strings.TrimSpace(c)) == want {
			return true
		}
	}
	return false
}

func sceneChoiceSet(plugins []PluginInfo, current, builtinLabel string, includeBuiltin bool, match func(PluginInfo) bool) ([]string, map[string]string) {
	keys := []string{}
	labels := map[string]string{}
	if includeBuiltin {
		keys = append(keys, "")
		labels[""] = builtinLabel
	} else {
		keys = append(keys, "")
		labels[""] = builtinLabel
	}
	seen := map[string]bool{}
	for _, p := range plugins {
		if !p.Enabled || !match(p) || strings.TrimSpace(p.ID) == "" || seen[p.ID] {
			continue
		}
		seen[p.ID] = true
		keys = append(keys, p.ID)
		labels[p.ID] = pluginDisplayName(p)
	}
	cur := strings.TrimSpace(current)
	if cur != "" && !seen[cur] {
		keys = append(keys, cur)
		label := cur
		for _, p := range plugins {
			if p.ID == cur {
				label = pluginDisplayName(p) + "（已停用）"
				break
			}
		}
		labels[cur] = label
	}
	return keys, labels
}

func parserRouteValue(raw, key string, ext bool) string {
	m := parseParserRouteMap(raw, ext)
	if ext {
		key = normalizeDotExt(key)
	} else {
		key = strings.ToLower(strings.TrimSpace(key))
	}
	return strings.TrimSpace(m[key])
}

func setParserRouteValue(raw, key, val string, ext bool) string {
	m := parseParserRouteMap(raw, ext)
	if ext {
		key = normalizeDotExt(key)
	} else {
		key = strings.ToLower(strings.TrimSpace(key))
	}
	val = strings.TrimSpace(val)
	if val == "" {
		delete(m, key)
	} else {
		m[key] = val
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sortStrings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+m[k])
	}
	return strings.Join(parts, ", ")
}

func sortStrings(vals []string) {
	for i := 1; i < len(vals); i++ {
		for j := i; j > 0 && vals[j] < vals[j-1]; j-- {
			vals[j], vals[j-1] = vals[j-1], vals[j]
		}
	}
}

func friendlyPluginFormat(ext string) string {
	ext = normalizeDotExt(ext)
	switch ext {
	case ".pdf":
		return "PDF"
	case ".docx":
		return "Word 文档 (.docx)"
	case ".doc":
		return "Word 文档 (.doc)"
	case ".epub":
		return "EPUB"
	case ".md", ".markdown":
		return "Markdown"
	case ".txt":
		return "纯文本 (.txt)"
	case ".html", ".htm":
		return "网页 (.html)"
	case ".rtf":
		return "RTF 文档"
	case ".pptx":
		return "演示文稿 (.pptx)"
	case ".xlsx":
		return "表格 (.xlsx)"
	case ".odt":
		return "OpenDocument 文档"
	case "":
		return "未知格式"
	default:
		return strings.ToUpper(strings.TrimPrefix(ext, ".")) + " 文档 (" + ext + ")"
	}
}

func pluginProcessingLabel(processing string) string {
	switch strings.ToLower(strings.TrimSpace(processing)) {
	case "local_service":
		return "本机服务"
	case "remote_service":
		return "远端服务"
	default:
		return "本地离线处理"
	}
}

func renderPluginConfigPage(tok Tokens, st *SettingsViewState, act SettingsActions) {
	pc := st.PluginConfig
	if pc == nil {
		return
	}
	pc.RefreshDerived()
	v.Key("plugin-config-page")
	v.Row().Gap(8).Items(v.Center).Children(func() {
		if v.Button("← 返回插件列表").Small().Ghost().Shrink(0).Clicked() && act.OnClosePluginConfig != nil {
			act.OnClosePluginConfig()
		}
		name := strings.TrimSpace(pc.PluginName)
		if name == "" {
			name = pc.PluginID
		}
		v.Text(name).FontSize(15).Bold().Color(tok.Text).Grow(1).Shrink(1).Ellipsis()
		if ver := strings.TrimSpace(pc.PluginVersion); ver != "" {
			v.Text("版本 " + ver).FontSize(11).Color(tok.TextFaint).Shrink(0)
		}
		Pill(pluginProcessingLabel(pc.EffectiveProcessing), tok.AccentSoft, tok.AccentText).Shrink(0)
	})
	if pc.ConfigStatus == "incomplete" || pc.ConfigStatus == "invalid" {
		v.Row().Gap(6).Items(v.Center).Children(func() {
			if pc.ConfigStatus == "incomplete" {
				Pill("待配置", tok.WarnBg, tok.WarnFg).Shrink(0)
				v.Text("请补全下方必填项后保存").FontSize(11.5).Color(tok.TextMuted).Shrink(1).Ellipsis()
			} else {
				Pill("配置异常", tok.DangerBg, tok.DangerFg).Shrink(0)
				v.Text("配置存在错误，请修正后重新保存").FontSize(11.5).Color(tok.TextMuted).Shrink(1).Ellipsis()
			}
		})
	}
	if msg := strings.TrimSpace(pc.SaveError); msg != "" {
		v.Wrap(msg).FontSize(12).Color(tok.DangerFg)
	}
	if msg := strings.TrimSpace(pc.SaveStatus); msg != "" {
		color := tok.Green
		if strings.Contains(msg, "撤销") {
			color = tok.WarnFg
		}
		v.Wrap(msg).FontSize(12).Color(color)
	}
	if pc.HasInsecureHTTP {
		v.Wrap("安全提示：目标地址使用未加密的 http:// 连接，文档内容可能被明文传输，请确认目标可信或改用 https://。").FontSize(11.5).Color(tok.WarnFg)
	}
	if pc.EffectiveProcessing == "remote_service" {
		v.Wrap("远端服务说明：经当前书库确认授权后可用于自动解析；每次目标地址变更后都需要重新确认。").FontSize(11.5).Color(tok.TextMuted)
	}
	v.Row().Height(1).FillWidth().Background(tok.BorderSub)

	var groups []string
	seen := map[string]bool{}
	for i := range pc.Fields {
		f := &pc.Fields[i]
		if !pc.fieldVisible(f) {
			continue
		}
		g := strings.TrimSpace(f.Group)
		if !seen[g] {
			seen[g] = true
			groups = append(groups, g)
		}
	}
	for _, g := range groups {
		if g != "" {
			v.Text(g).FontSize(12).Bold().Color(tok.TextMuted).PadTop(4)
		}
		v.Column().Children(func() {
			for i := range pc.Fields {
				f := &pc.Fields[i]
				if strings.TrimSpace(f.Group) != g || !pc.fieldVisible(f) {
					continue
				}
				renderPluginConfigField(tok, pc, f, act)
			}
		})
	}

	v.Row().Gap(8).PadTop(6).Items(v.Center).Children(func() {
		if v.Button("保存配置").Icon(IconCheck).Small().Disabled(pc.Busy).Clicked() && act.OnSavePluginConfig != nil {
			act.OnSavePluginConfig(false)
		}
		if v.Button("保存并测试").Small().Disabled(pc.Busy).Clicked() && act.OnSavePluginConfig != nil {
			act.OnSavePluginConfig(true)
		}
		if v.Button("返回").Small().Ghost().Clicked() && act.OnClosePluginConfig != nil {
			act.OnClosePluginConfig()
		}
	})
}

func renderPluginConfigField(tok Tokens, pc *PluginConfigPageState, f *PluginConfigFieldState, act SettingsActions) {
	label := strings.TrimSpace(f.Label)
	if label == "" {
		label = f.Key
	}
	if f.Required {
		label += " *"
	}
	v.Key("plugin-setting:" + f.Key)
	v.Column().Children(func() {
		v.Row().PadY(10).Gap(16).Items(v.Start).Children(func() {
			v.Column().Gap(2).Grow(1).Shrink(1).Width(0).Children(func() {
				v.Text(label).FontSize(13).Bold().Color(tok.Text).Ellipsis()
				if desc := strings.TrimSpace(f.Description); desc != "" {
					v.Wrap(desc).FontSize(11).Color(tok.TextFaint)
				}
			})
			v.Column().Grow(1).Width(0).Gap(4).Children(func() {
				switch f.Type {
				case "select":
					choices := make([]string, 0, len(f.Options))
					labels := make(map[string]string, len(f.Options))
					for _, o := range f.Options {
						choices = append(choices, o.Value)
						labels[o.Value] = o.Label
					}
					sel := v.Select(&f.Choice, choices, func(k string) string { return labels[k] }).FillWidth()
					if strings.TrimSpace(f.Choice) == "" {
						sel = sel.Placeholder("请选择")
					}
					if sel.Changed() {
						pc.RefreshDerived()
					}
					var descs []string
					for _, o := range f.Options {
						if d := strings.TrimSpace(o.Description); d != "" {
							descs = append(descs, o.Label+"："+d)
						}
					}
					if len(descs) > 0 {
						v.Wrap(strings.Join(descs, "；")).FontSize(11).Color(tok.TextFaint)
					}
				case "bool":
					if v.Switch(&f.Bool, "").Changed() {
						pc.RefreshDerived()
					}
				case "secret":
					status := f.SecretStatus
					if pc.ClearedSecrets[f.Key] {
						status = "cleared"
					}
					placeholder := "请输入"
					switch status {
					case "set":
						placeholder = "留空保持不变"
					case "detached":
						placeholder = "请重新填写"
					}
					v.Row().Gap(8).Items(v.Center).Children(func() {
						v.TextField(&f.Secret, f.Label, placeholder).Secure().Grow(1)
						if status == "set" || status == "detached" {
							if v.Button("清除密钥").XSmall().Outline().Shrink(0).Clicked() {
								pc.ClearedSecrets[f.Key] = true
								f.Secret = ""
								pc.RefreshDerived()
							}
						}
					})
					text, color := pluginSecretStatusLabel(tok, status)
					if text != "" {
						v.Text(text).FontSize(11).Color(color)
					}
				case "path":
					v.Row().Gap(8).Items(v.Center).Children(func() {
						v.TextField(&f.Text, f.Label, f.Placeholder).Mono().Grow(1)
						if v.Button("选择…").XSmall().Outline().Shrink(0).Clicked() && act.OnPickPluginConfigPath != nil {
							act.OnPickPluginConfigPath(f.Key)
						}
					})
					kindHint := "选择本地目录"
					if f.PathKind == "file" {
						kindHint = "选择本地文件"
					}
					v.Text(kindHint).FontSize(11).Color(tok.TextFaint)
				case "int", "number":
					v.TextField(&f.Text, f.Label, f.Placeholder).Mono().Width(200)
					if hint := pluginNumberRangeHint(f); hint != "" {
						v.Text(hint).FontSize(11).Color(tok.TextFaint)
					}
				default: // string, url
					field := v.TextField(&f.Text, f.Label, f.Placeholder).FillWidth()
					if f.Readonly {
						field = field.ReadOnly(true)
					}
					if f.Type == "url" && endpointIsInsecure(f.Text) {
						v.Wrap("未加密连接：http:// 会明文传输文档内容，请改用 https://。").FontSize(11).Color(tok.WarnFg)
					}
				}
				if f.Type != "select" && f.Type != "bool" {
					pc.RefreshDerived()
				}
				if errMsg := strings.TrimSpace(f.Error); errMsg != "" {
					v.Wrap(errMsg).FontSize(11).Color(tok.DangerFg)
				}
			})
		})
		v.Row().Height(1).FillWidth().Background(tok.BorderSub)
	})
}

func pluginSecretStatusLabel(tok Tokens, status string) (string, gfx.Color) {
	switch status {
	case "cleared":
		return "保存后将清除密钥", tok.WarnFg
	case "set":
		return "已配置（留空保持不变）", tok.Green
	case "detached":
		return "目标已变更，需重新填写", tok.WarnFg
	case "unset":
		return "未配置", tok.TextMuted
	default:
		return "", tok.TextMuted
	}
}

func pluginNumberRangeHint(f *PluginConfigFieldState) string {
	kind := "数字"
	if f.Type == "int" {
		kind = "整数"
	}
	lo, hi := "", ""
	if f.Min != nil {
		lo = strconv.FormatFloat(*f.Min, 'f', -1, 64)
	}
	if f.Max != nil {
		hi = strconv.FormatFloat(*f.Max, 'f', -1, 64)
	}
	switch {
	case lo != "" && hi != "":
		return kind + " · 范围 " + lo + "–" + hi
	case lo != "":
		return kind + " · 最小值 " + lo
	case hi != "":
		return kind + " · 最大值 " + hi
	default:
		return kind
	}
}

func humanByteSize(n int64) string {
	if n < 1024 {
		if n < 0 {
			n = 0
		}
		return fmt.Sprintf("%d B", n)
	}
	if n < 1024*1024 {
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	}
	return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
}

func shortDigest(d string) string {
	d = strings.TrimSpace(d)
	if len(d) > 12 {
		return d[:12] + "…"
	}
	return d
}

func parseCSVList(raw string) []string {
	raw = strings.ReplaceAll(raw, "，", ",")
	raw = strings.ReplaceAll(raw, ";", ",")
	raw = strings.ReplaceAll(raw, "；", ",")
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

func parsePluginArgs(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	if strings.Contains(raw, "\n") {
		var out []string
		for _, line := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
			if line = strings.TrimSpace(line); line != "" {
				out = append(out, line)
			}
		}
		return out
	}
	var args []string
	var cur strings.Builder
	var quote rune
	inToken := false
	for _, r := range raw {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '"' || r == '\'':
			quote = r
			inToken = true
		case r == ' ' || r == '\t':
			if inToken {
				args = append(args, cur.String())
				cur.Reset()
				inToken = false
			}
		default:
			cur.WriteRune(r)
			inToken = true
		}
	}
	if inToken {
		args = append(args, cur.String())
	}
	return args
}

func parseParserRouteMap(raw string, ext bool) map[string]string {
	raw = strings.ReplaceAll(raw, "，", ",")
	raw = strings.ReplaceAll(raw, "；", ",")
	raw = strings.ReplaceAll(raw, ";", ",")
	raw = strings.ReplaceAll(raw, "\r\n", ",")
	raw = strings.ReplaceAll(raw, "\n", ",")
	out := map[string]string{}
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		idx := strings.IndexAny(part, "=:")
		if idx <= 0 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(part[:idx]))
		val := strings.TrimSpace(part[idx+1:])
		if key == "" || val == "" {
			continue
		}
		if ext && !strings.HasPrefix(key, ".") {
			key = "." + key
		}
		out[key] = val
	}
	return out
}
