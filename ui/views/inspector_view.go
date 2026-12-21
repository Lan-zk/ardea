package views

import (
	"fmt"
	"strings"

	"github.com/vivaui/viva/gfx"
	v "github.com/vivaui/viva/ui"
)

// StanceItem represents one book/author's attributed position for a concept or topic.
type StanceItem struct {
	Author    string
	BookTitle string
	Position  string
	AnchorID  string
}

// BacklinkItem represents a Wiki page referencing the currently read section.
type BacklinkItem struct {
	Slug     string
	Title    string
	PageType string
	Snippet  string
}

// InspectorState holds state for the context-aware Right Companion Inspector.
type InspectorState struct {
	Open bool
	Tab  string // "source" | "stances" | "backlinks" | "annotations"

	AnchorID     string
	BookTitle    string
	SectionTitle string
	Status       string // "active" | "needs_review" | "missing"
	Excerpt      string
	OldExcerpt   string
	Similarity   float64

	Stances            []StanceItem
	Backlinks          []BacklinkItem
	Annotations        []Annotation
	NewNote            string
	SelectedPassageNum int
	SelectedQuote      string
}

// InspectorActions wires Companion Inspector interactions to the app controller.
type InspectorActions struct {
	OnClose            func()
	OnSelectTab        func(tab string)
	OnConfirmAnchor    func(anchorID string)
	OnRejectAnchor     func(anchorID string)
	OnJumpReader       func(anchorID string)
	OnOpenWiki         func(slug string)
	OnAddAnnotation    func(note string)
	OnDeleteAnnotation func(id string)
	OnClearQuote       func()
}

// RenderInspector renders the seamless Right Companion Inspector.
func RenderInspector(tok Tokens, st *InspectorState, isReader bool, act InspectorActions) {
	v.Row().Grow(1).FillHeight().Children(func() {
		v.Row().Width(1).FillHeight().Background(tok.Border)
		v.Column().Grow(1).Background(tok.Bg).FillHeight().Children(func() {
			// Top segmented tab bar + close button.
			v.Row().PadX(12).PadY(8).Gap(6).Items(v.Center).Children(func() {
				v.Row().Background(tok.CardAlt).Radius(7).Pad(2).Gap(2).Grow(1).Children(func() {
					if isReader {
						if st.Tab != "backlinks" && st.Tab != "annotations" {
							st.Tab = "backlinks"
						}
						if segBtnGrow(tok, "反链", st.Tab == "backlinks") {
							st.Tab = "backlinks"
							if act.OnSelectTab != nil {
								act.OnSelectTab("backlinks")
							}
						}
						if segBtnGrow(tok, "批注", st.Tab == "annotations") {
							st.Tab = "annotations"
							if act.OnSelectTab != nil {
								act.OnSelectTab("annotations")
							}
						}
					} else {
						if st.Tab != "source" && st.Tab != "stances" {
							st.Tab = "source"
						}
						if segBtnGrow(tok, "原文", st.Tab == "source") {
							st.Tab = "source"
							if act.OnSelectTab != nil {
								act.OnSelectTab("source")
							}
						}
						if segBtnGrow(tok, "观点", st.Tab == "stances") {
							st.Tab = "stances"
							if act.OnSelectTab != nil {
								act.OnSelectTab("stances")
							}
						}
					}
				})
				if v.Button("").Icon(IconClose).IconOnly().XSmall().Ghost().Clicked() && act.OnClose != nil {
					act.OnClose()
				}
			})
			v.Row().Height(1).FillWidth().Background(tok.BorderSub)

			v.Column().Pad(14).Gap(10).Grow(1).Children(func() {
				switch st.Tab {
				case "stances":
					if len(st.Stances) == 0 {
						v.Column().Background(tok.CardAlt).Border(1, tok.Border).Radius(8).Pad(12).Children(func() {
							v.Wrap("当前页面暂无已抽取的分书立场对比。点击段落引文或重编此页可生成。").FontSize(12).Color(tok.TextMuted)
						})
						return
					}
					v.Scroll().Grow(1).Children(func() {
						v.Column().Gap(8).Children(func() {
							for i, sc := range st.Stances {
								item := sc
								v.KeyInt(i)
								v.Column().Background(tok.Card).Border(1, tok.Border).Radius(8).PadX(12).PadY(10).Gap(6).Children(func() {
									v.Row().Gap(6).Items(v.Center).Children(func() {
										Pill(TruncateLabel(orDefault(item.Author, "未知作者"), 14), tok.AccentSoft, tok.AccentText)
										v.Text(TruncateLabel(item.BookTitle, 16)).FontSize(11).Color(tok.TextMuted)
									})
									v.Wrap(item.Position).FontSize(12).Color(tok.Text)
									v.Row().Children(func() {
										v.Spacer()
										if v.Button("定位原文").Small().Ghost().Clicked() && act.OnJumpReader != nil {
											act.OnJumpReader(item.AnchorID)
										}
									})
								})
							}
						})
					})

				case "backlinks":
					if len(st.Backlinks) == 0 {
						v.Column().Background(tok.CardAlt).Border(1, tok.Border).Radius(8).Pad(12).Children(func() {
							v.Wrap("当前章节暂未被 Wiki 条目引用。").FontSize(12).Color(tok.TextMuted)
						})
						return
					}
					v.Scroll().Grow(1).Children(func() {
						v.Column().Gap(8).Children(func() {
							for i, bl := range st.Backlinks {
								item := bl
								tBg, tFg := WikiTypeBadgeColors(tok, item.PageType)
								v.KeyInt(i)
								v.Column().Background(tok.Card).Border(1, tok.Border).Radius(8).PadX(12).PadY(10).Gap(6).Children(func() {
									v.Row().Gap(6).Items(v.Center).Children(func() {
										Pill(WikiTypeLabel(item.PageType), tBg, tFg)
										v.Text(TruncateLabel(item.Title, 18)).FontSize(12.5).Bold().Color(tok.Text)
									})
									v.Wrap(item.Snippet).FontSize(11.5).Color(tok.TextMuted)
									v.Row().Children(func() {
										v.Spacer()
										if v.Button("打开 Wiki").Small().Secondary().Clicked() && act.OnOpenWiki != nil {
											act.OnOpenWiki(item.Slug)
										}
									})
								})
							}
						})
					})

				case "annotations":
					v.Scroll().Grow(1).Children(func() {
						v.Column().Gap(8).Children(func() {
							if len(st.Annotations) == 0 {
								v.Wrap("暂无批注，在下方输入阅读心得并保存。").FontSize(12).Color(tok.TextMuted)
								return
							}
							for i, a := range st.Annotations {
								ann := a
								v.KeyInt(i)
								v.Column().Background(tok.Card).Border(1, tok.Border).Radius(8).PadX(10).PadY(8).Gap(4).Children(func() {
									v.Row().Gap(6).Items(v.Center).Children(func() {
										if label, bg, fg, ok := annotationStatusBadge(tok, ann); ok {
											Pill(label, bg, fg)
										}
										v.Text(ann.CreatedAt).FontSize(10).Color(tok.TextFaint).Grow(1)
										if v.Button("删除").XSmall().Ghost().Clicked() && act.OnDeleteAnnotation != nil {
											act.OnDeleteAnnotation(ann.ID)
										}
									})
									quote := strings.TrimSpace(ann.Quote)
									if quote == "" && ann.Original != nil {
										quote = strings.TrimSpace(ann.Original.Quote)
									}
									if quote == "" && ann.Anchor != nil {
										quote = strings.TrimSpace(ann.Anchor.Exact)
									}
									if quote != "" {
										v.Column().Background(tok.CardAlt).Border(1, tok.BorderSub).Radius(6).PadX(8).PadY(5).Children(func() {
											v.Wrap("“" + TruncateLabel(quote, 120) + "”").FontSize(11.5).Color(tok.TextMuted)
										})
									}
									v.Wrap(ann.Note).FontSize(12).Color(tok.Text)
									if ann.SourceRemoved {
										v.Wrap("来源已移除（source_removed）：原典书目已不在当前书库，批注快照仍保留。").FontSize(11).Color(tok.DangerFg)
									}
								})
							}
						})
					})
					v.Divider()
					if strings.TrimSpace(st.SelectedQuote) != "" {
						v.Column().Background(tok.CardAlt).Border(1, tok.BorderSub).Radius(7).PadX(9).PadY(6).Gap(3).Children(func() {
							v.Row().Items(v.Center).Gap(4).Children(func() {
								targetLbl := "锚定目标"
								if st.SelectedPassageNum > 0 {
									targetLbl = fmt.Sprintf("锚定目标 · 第 %d 段", st.SelectedPassageNum)
								}
								v.Text(targetLbl).FontSize(11).Bold().Color(tok.AccentText).Grow(1)
								if v.Button("取消选段").XSmall().Ghost().Clicked() && act.OnClearQuote != nil {
									act.OnClearQuote()
								}
							})
							v.Wrap("“" + TruncateLabel(st.SelectedQuote, 68) + "”").FontSize(11).Color(tok.TextMuted)
						})
					} else {
						v.Wrap("当前为章节级批注（点击正文段落即可锚定到原典）").FontSize(11).Color(tok.TextFaint)
					}
					v.TextField(&st.NewNote, "", "记下批注或疑问...")
					if v.Button("保存批注").Small().FillWidth().Clicked() && act.OnAddAnnotation != nil && strings.TrimSpace(st.NewNote) != "" {
						act.OnAddAnnotation(st.NewNote)
					}

				default: // "source"
					if strings.TrimSpace(st.AnchorID) == "" {
						v.Column().Background(tok.CardAlt).Border(1, tok.Border).Radius(8).Pad(14).Children(func() {
							v.Wrap("点击 Wiki、问答或产出中的任意 [^n] 引文角标，在此即时核对原典逐字依据。").FontSize(12).Color(tok.TextMuted)
						})
						return
					}
					statusLabel, sBg, sFg := "已验证 · active", tok.DirectBg, tok.DirectFg
					switch st.Status {
					case "", "active":
					case "needs_review":
						statusLabel, sBg, sFg = "待复核 · needs_review", tok.WarnBg, tok.WarnFg
					case "orphaned":
						statusLabel, sBg, sFg = "已孤立 · orphaned", tok.DangerBg, tok.DangerFg
					case "source_removed":
						statusLabel, sBg, sFg = "来源已移除 · source_removed", tok.DangerBg, tok.DangerFg
					case "missing":
						statusLabel, sBg, sFg = "原文缺失 · missing", tok.DangerBg, tok.DangerFg
					default:
						statusLabel, sBg, sFg = "未知状态 · "+st.Status, tok.WarnBg, tok.WarnFg
					}
					v.Scroll().Grow(1).Children(func() {
						v.Column().Gap(10).Children(func() {
							v.Row().Items(v.Center).Children(func() {
								Pill(statusLabel, sBg, sFg)
								v.Spacer()
								v.Text(TruncateLabel(st.AnchorID, 14)).FontSize(11).Mono().Color(tok.TextFaint)
							})
							v.Column().Background(tok.CardAlt).Border(1, tok.Border).Radius(8).Pad(14).Gap(6).Children(func() {
								v.Text(TruncateLabel(orDefault(st.BookTitle, "原典书目"), 24) + " · " + TruncateLabel(st.SectionTitle, 14)).FontSize(11.5).Bold().Color(tok.TextMuted)
								v.Wrap("“" + orDefault(st.Excerpt, "暂无原文摘录") + "”").FontSize(13).Color(tok.Text)
							})
							if st.Status == "needs_review" {
								if st.OldExcerpt != "" || st.Similarity > 0 {
									v.Column().Border(1, tok.Border).Radius(8).Pad(10).Gap(6).Children(func() {
										if st.OldExcerpt != "" {
											v.Column().Background(tok.RedSoft).Radius(5).Pad(8).Children(func() {
												v.Wrap("- " + st.OldExcerpt).FontSize(11.5).Color(tok.Red)
											})
										}
										v.Column().Background(tok.DirectBg).Radius(5).Pad(8).Children(func() {
											v.Wrap("+ " + orDefault(st.Excerpt, "新版修订文本")).FontSize(11.5).Color(tok.DirectFg)
										})
									})
								}
								if v.Button("确认迁移为 active").Icon(IconCheck).Small().FillWidth().Clicked() && act.OnConfirmAnchor != nil {
									act.OnConfirmAnchor(st.AnchorID)
								}
								if v.Button("标记失锚 (拒绝)").Small().DangerOutline().FillWidth().Clicked() && act.OnRejectAnchor != nil {
									act.OnRejectAnchor(st.AnchorID)
								}
							}
							if st.Status == "orphaned" {
								v.Wrap("锚点对应原典段落已不存在（orphaned），请复核或重新定位。").FontSize(11.5).Color(tok.DangerFg)
							}
							if st.Status == "source_removed" {
								v.Wrap("原典书目已移除（source_removed），仅保留引文快照。").FontSize(11.5).Color(tok.DangerFg)
							}
							if v.Button("在精读器打开").Small().Outline().FillWidth().Clicked() && act.OnJumpReader != nil {
								act.OnJumpReader(st.AnchorID)
							}
						})
					})
				}
			})
		})
	})
}

func segBtnGrow(tok Tokens, label string, active bool) bool {
	bg := tok.CardAlt
	fg := tok.TextMuted
	if active {
		bg = tok.Card
		fg = tok.Text
	}
	v.Key("iseg:" + label)
	r := v.Row().Background(bg).Radius(5).PadY(5).Grow(1).Justify(v.Center).Items(v.Center).Hit(v.ID(), label).Children(func() {
		t := v.Text(label).FontSize(12).Color(fg)
		if active {
			t.Bold()
		}
	})
	return r.Clicked()
}

func annotationStatusBadge(tok Tokens, ann Annotation) (label string, bg, fg gfx.Color, show bool) {
	if ann.SourceRemoved {
		return "source_removed · 来源已移除", tok.DangerBg, tok.DangerFg, true
	}
	if ann.Anchor == nil {
		return "", gfx.Color{}, gfx.Color{}, false
	}
	switch strings.ToLower(strings.TrimSpace(string(ann.Anchor.Status))) {
	case "needs_review":
		return "needs_review · 待复核", tok.WarnBg, tok.WarnFg, true
	case "orphaned":
		return "orphaned · 已孤立", tok.DangerBg, tok.DangerFg, true
	case "source_removed":
		return "source_removed · 来源已移除", tok.DangerBg, tok.DangerFg, true
	case "active", "":
		return "active · 已验证", tok.DirectBg, tok.DirectFg, true
	default:
		s := strings.TrimSpace(string(ann.Anchor.Status))
		return s, tok.CardAlt, tok.TextMuted, true
	}
}
