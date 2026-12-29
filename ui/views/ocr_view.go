package views

import (
	"fmt"
	"strings"

	"github.com/vivaui/viva/gfx"
	v "github.com/vivaui/viva/ui"
)

// BookOCRPreview summarizes the migration impact before replacing a low-text revision.
type BookOCRPreview struct {
	AddedTextPages             int
	AddedTextChars             int
	ExactAnchors               int
	NeedsReviewAnchors         int
	OrphanedAnchors            int
	UnmappedSectionAnnotations int
	QualityOK                  bool
	QualityReason              string
	RequiresConfirmation       bool
}

// BookOCRState tracks one background OCR preview/commit flow shared by Library and Reader.
type BookOCRState struct {
	BookID     string
	BookTitle  string
	ParserID   string
	ParserName string
	Stage      string // "previewing" | "preview_ready" | "committing"
	Busy       bool
	Progress   float32
	Status     string
	Error      string
	Preview    *BookOCRPreview
}

func (s *BookOCRState) Active() bool {
	if s == nil {
		return false
	}
	return s.BookID != "" || s.Busy || s.Preview != nil || strings.TrimSpace(s.Error) != ""
}

// ImpactLine renders the human-readable impact confirmation sentence.
func (s *BookOCRState) ImpactLine() string {
	if s == nil || s.Preview == nil {
		return ""
	}
	p := s.Preview
	return fmt.Sprintf("新增 %d 页文字（%d 字）；%d 条引用可准确保留，%d 条需复核，%d 条批注无法定位",
		p.AddedTextPages, p.AddedTextChars, p.ExactAnchors, p.NeedsReviewAnchors, p.OrphanedAnchors+p.UnmappedSectionAnnotations)
}

// BookOCRActions wires OCR guidance and confirmation controls.
type BookOCRActions struct {
	OnStart       func(bookID string)
	OnAdopt       func()
	OnCancel      func()
	OnKeep        func()
	OnOpenPlugins func()
}

// LowTextOCRGuide describes the candidate OCR plugin and its target or config state.
type LowTextOCRGuide struct {
	PluginName  string
	TargetHint  string
	NeedsConfig bool
}

// RenderLowTextGuide shows the top-of-reader guidance for a scanned / low-text book.
func RenderLowTextGuide(tok Tokens, bookID, pluginName string, act BookOCRActions) {
	RenderLowTextGuideEx(tok, bookID, LowTextOCRGuide{PluginName: pluginName}, act)
}

// RenderLowTextGuideEx shows OCR guidance including remote target hints and config requirements.
func RenderLowTextGuideEx(tok Tokens, bookID string, guide LowTextOCRGuide, act BookOCRActions) {
	v.Key("low-text-guide")
	v.Column().Background(tok.WarnBg).Border(1, tok.WarnFg).Radius(8).PadX(12).PadY(10).Gap(8).Children(func() {
		v.Wrap("未提取到足够文字，可能是扫描文档或图片型 PDF。").FontSize(12.5).Color(tok.WarnFg)
		v.Row().Gap(8).Items(v.Center).Children(func() {
			if guide.NeedsConfig {
				if v.Button("待配置 · 前往配置").Small().Clicked() && act.OnOpenPlugins != nil {
					act.OnOpenPlugins()
				}
				if strings.TrimSpace(guide.PluginName) != "" {
					v.Text("将使用 " + guide.PluginName + "（需先完成配置）").FontSize(11.5).Color(tok.WarnFg)
				}
			} else if strings.TrimSpace(guide.PluginName) != "" {
				if v.Button("重新识别文字").Icon(IconCheck).Small().Clicked() && act.OnStart != nil {
					act.OnStart(bookID)
				}
				hint := "将使用 " + guide.PluginName
				if strings.TrimSpace(guide.TargetHint) != "" {
					hint += " · " + guide.TargetHint
				}
				v.Text(hint).FontSize(11.5).Color(tok.WarnFg).Shrink(1).Ellipsis()
			} else {
				if v.Button("未提取到足够文字 · 前往安装识别插件").Small().Clicked() && act.OnOpenPlugins != nil {
					act.OnOpenPlugins()
				}
			}
		})
	})
}

// RenderBookOCRPanel renders the progress or impact confirmation card.
func RenderBookOCRPanel(tok Tokens, ocr *BookOCRState, act BookOCRActions) {
	if ocr == nil || !ocr.Active() {
		return
	}
	v.Key("book-ocr-panel")
	GlassSurface(tok, v.Column().Pad(18).Gap(12), tok.GlassCard, 18).Children(func() {
		title := "OCR 识别升级预览"
		if strings.TrimSpace(ocr.BookTitle) != "" {
			title += " · " + TruncateLabel(ocr.BookTitle, 28)
		}
		v.Row().Gap(8).Items(v.Center).Children(func() {
			v.Text(title).FontSize(15).Weight(gfx.WeightSemibold).Color(tok.Text).Grow(1)
			if strings.TrimSpace(ocr.ParserName) != "" {
				Pill(ocr.ParserName, tok.AccentSoft, tok.AccentText)
			}
		})
		if ocr.Busy {
			status := strings.TrimSpace(ocr.Status)
			if status == "" {
				status = "正在处理…"
			}
			pct := ocr.Progress
			if pct < 0 {
				pct = 0
			}
			if pct > 1 {
				pct = 1
			}
			v.Row().Gap(10).Items(v.Center).Children(func() {
				v.Progress(pct).Width(220)
				v.Text(status).FontSize(12).Color(tok.TextMuted).Grow(1)
				if v.Button("取消").XSmall().Outline().Clicked() && act.OnCancel != nil {
					act.OnCancel()
				}
			})
		}
		if p := ocr.Preview; p != nil {
			v.Column().Background(tok.Paper).Border(1, tok.BorderSub).Radius(12).Pad(14).Gap(8).Children(func() {
				v.Row().Gap(12).Children(func() {
					v.Column().Grow(1).Gap(2).Children(func() {
						v.Text("新增可检索文本").FontSize(11).Color(tok.TextMuted)
						v.Text(fmt.Sprintf("+%d 页 · %d 字", p.AddedTextPages, p.AddedTextChars)).FontSize(13.5).Mono().Weight(gfx.WeightSemibold).Color(tok.Text)
					})
					v.Column().Grow(1).Gap(2).Children(func() {
						v.Text("准确保留引文").FontSize(11).Color(tok.TextMuted)
						v.Text(fmt.Sprintf("%d 条 active", p.ExactAnchors)).FontSize(13.5).Mono().Weight(gfx.WeightSemibold).Color(tok.DirectFg)
					})
				})
				v.Row().Gap(12).Children(func() {
					v.Column().Grow(1).Gap(2).Children(func() {
						v.Text("需人工复核批注").FontSize(11).Color(tok.TextMuted)
						v.Text(fmt.Sprintf("%d 处 needs_review", p.NeedsReviewAnchors)).FontSize(13.5).Mono().Weight(gfx.WeightSemibold).Color(tok.WarnFg)
					})
					v.Column().Grow(1).Gap(2).Children(func() {
						v.Text("无法定位批注").FontSize(11).Color(tok.TextMuted)
						v.Text(fmt.Sprintf("%d 处", p.OrphanedAnchors+p.UnmappedSectionAnnotations)).FontSize(13.5).Mono().Weight(gfx.WeightSemibold).Color(tok.Text)
					})
				})
				if line := ocr.ImpactLine(); line != "" {
					v.Wrap(line).FontSize(12).Color(tok.TextMuted)
				}
			})
			if !p.QualityOK {
				reason := strings.TrimSpace(p.QualityReason)
				if reason == "" {
					reason = "识别结果未达到默认采纳标准"
				}
				v.Wrap("质量提示：" + reason + "。仍可采用，但请复核内容。").FontSize(11.5).Color(tok.WarnFg)
			}
			v.Row().Gap(8).Justify(v.End).Children(func() {
				if v.Button("保留当前版本").Small().Outline().Clicked() && act.OnKeep != nil {
					act.OnKeep()
				}
				if v.Button("采用新版本").Icon(IconCheck).Small().Primary().Clicked() && act.OnAdopt != nil {
					act.OnAdopt()
				}
			})
		}
		if errMsg := strings.TrimSpace(ocr.Error); errMsg != "" {
			v.Wrap("识别失败：" + errMsg).FontSize(12).Color(tok.DangerFg)
			if !ocr.Busy && strings.TrimSpace(ocr.BookID) != "" {
				v.Row().Gap(8).Children(func() {
					if v.Button("重新识别文字").Small().Outline().Clicked() && act.OnStart != nil {
						act.OnStart(ocr.BookID)
					}
					if v.Button("保留当前版本").Small().Ghost().Clicked() && act.OnKeep != nil {
						act.OnKeep()
					}
				})
			}
		}
	})
}
