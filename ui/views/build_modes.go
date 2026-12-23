package views

import "strings"

// NormalizeBuildMode maps legacy aliases ("", "preview") to canonical build modes.
func NormalizeBuildMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "", "preview", "inspect":
		return "inspect"
	case "full":
		return "full"
	case "deep":
		return "deep"
	default:
		return strings.ToLower(strings.TrimSpace(mode))
	}
}

// BuildModeLabel returns the unified reader-facing Chinese label for a build mode.
func BuildModeLabel(mode string) string {
	switch NormalizeBuildMode(mode) {
	case "full":
		return "整理成库"
	case "deep":
		return "后台深研"
	default:
		return "快速预读"
	}
}

// BuildModeHint explains time expectation and behavior in plain reader language.
func BuildModeHint(mode string) string {
	switch NormalizeBuildMode(mode) {
	case "full":
		return "逐章提炼核心概念、观点与 Wiki 页面（通常数分钟）。"
	case "deep":
		return "长耗时逐章深读、跨章核对与导图/矩阵生成（后台运行、可随时暂停并断点续跑，期间可正常阅读与搜索）。"
	default:
		return "抽样梳理全书骨架与待验证假设（约 0.5–2 分钟，不覆盖已有笔记）。"
	}
}

// ReadingLensOptions lists the 6 composable reading lenses plus auto mode.
var ReadingLensOptions = []string{
	"",
	"expository",
	"practical",
	"fiction",
	"history",
	"anthology",
	"reference",
}

// ReadingLensLabel returns the localized label for a reading lens.
func ReadingLensLabel(lens string) string {
	switch strings.ToLower(strings.TrimSpace(lens)) {
	case "expository":
		return "论说 / 学术"
	case "practical":
		return "实用 / 工程"
	case "fiction":
		return "小说 / 戏剧"
	case "history":
		return "历史 / 传记"
	case "anthology":
		return "文集 / 散文"
	case "reference":
		return "参考 / 手册"
	default:
		return "自动（按体裁/预读）"
	}
}

// ReadingLensDescription explains how a lens adapts mindmap & matrix axes.
func ReadingLensDescription(lens string) string {
	switch strings.ToLower(strings.TrimSpace(lens)) {
	case "expository":
		return "按「核心问题 × 主张 / 条件限定 / 反论」组织论证与反驳链。"
	case "practical":
		return "按「任务主题 × 前置条件 / 步骤 / 陷阱例外」组织可操作结构。"
	case "fiction":
		return "按「人物 × 场景」区分所知与实情，保留叙述顺序与故事时间。"
	case "history":
		return "按「事件议题 × 史料 / 时间 / 史家解释」区分原始记载与推论。"
	case "anthology":
		return "按「单篇 × 母题 / 声音」独立阅读，避免强行跨篇串联因果。"
	case "reference":
		return "按「词条 × 参数 / 版本 / 例外」组织速查矩阵。"
	default:
		return "未指定时由书籍体裁与预读分析自动建议最合适的观察视角。"
	}
}

// EvidenceRelationLabel translates internal edge relation names for readers.
func EvidenceRelationLabel(rel string) string {
	switch strings.ToLower(strings.TrimSpace(rel)) {
	case "supports":
		return "支撑"
	case "refutes":
		return "反驳"
	case "qualifies":
		return "限定"
	case "supersedes":
		return "修正"
	case "resolves":
		return "解析"
	case "foreshadows":
		return "伏笔"
	case "defines":
		return "定义"
	case "answers":
		return "回答"
	case "cites":
		return "引用"
	case "cross_ref":
		return "互参"
	default:
		return rel
	}
}
