package views

import (
	"strings"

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

	Stances     []StanceItem
	Backlinks   []BacklinkItem
	Annotations []Annotation
	NewNote     string
}

// InspectorActions wires Companion Inspector interactions to the app controller.
type InspectorActions struct {
	OnClose            func()
	OnSelectTab        func(tab string)
	OnConfirmAnchor    func(anchorID string)
	OnJumpReader       func(anchorID string)
	OnOpenWiki         func(slug string)
	OnAddAnnotation    func(note string)
	OnDeleteAnnotation func(id string)
}

// RenderInspector renders the seamless Right Companion Inspector matching ardea-workbench-b.html.
func RenderInspector(c v.C, tok Tokens, st *InspectorState, isReader bool, act InspectorActions) {
	v.Row(c).Grow(1).FillHeight().Children(func() {
		v.Row(c).Width(1).FillHeight().Background(tok.Border)
		v.Column(c).Grow(1).Background(tok.Bg).FillHeight().Children(func() {
			// Top segmented tab bar + close button.
			v.Row(c).PadX(12).PadY(8).Gap(6).Items(v.Center).Children(func() {
				v.Row(c).Background(tok.CardAlt).Radius(7).Pad(2).Gap(2).Grow(1).Children(func() {
					if isReader {
						if st.Tab != "backlinks" && st.Tab != "annotations" {
							st.Tab = "backlinks"
						}
						if segBtnGrow(c, tok, "反链", st.Tab == "backlinks") {
							st.Tab = "backlinks"
							if act.OnSelectTab != nil {
								act.OnSelectTab("backlinks")
							}
						}
						if segBtnGrow(c, tok, "批注", st.Tab == "annotations") {
							st.Tab = "annotations"
							if act.OnSelectTab != nil {
								act.OnSelectTab("annotations")
							}
						}
					} else {
						if st.Tab != "source" && st.Tab != "stances" {
							st.Tab = "source"
						}
						if segBtnGrow(c, tok, "原文", st.Tab == "source") {
							st.Tab = "source"
							if act.OnSelectTab != nil {
								act.OnSelectTab("source")
							}
						}
						if segBtnGrow(c, tok, "观点", st.Tab == "stances") {
							st.Tab = "stances"
							if act.OnSelectTab != nil {
								act.OnSelectTab("stances")
							}
						}
					}
				})
				if v.Button(c, "").Icon(IconClose).IconOnly().XSmall().Ghost().Clicked() && act.OnClose != nil {
					act.OnClose()
				}
			})
			v.Row(c).Height(1).FillWidth().Background(tok.BorderSub)

			v.Column(c).Pad(14).Gap(10).Grow(1).Children(func() {
				switch st.Tab {
				case "stances":
					if len(st.Stances) == 0 {
						v.Column(c).Background(tok.CardAlt).Border(1, tok.Border).Radius(8).Pad(12).Children(func() {
							v.Wrap(c, "当前页面暂无已抽取的分书立场对比。点击段落引文或重编此页可生成。").FontSize(12).Color(tok.TextMuted)
						})
						return
					}
					v.Scroll(c).Grow(1).Children(func() {
						v.Column(c).Gap(8).Children(func() {
							for i, sc := range st.Stances {
								item := sc
								v.Column(c.KeyInt(i)).Background(tok.Card).Border(1, tok.Border).Radius(8).PadX(12).PadY(10).Gap(6).Children(func() {
									v.Row(c).Gap(6).Items(v.Center).Children(func() {
										Pill(c, TruncateLabel(orDefault(item.Author, "未知作者"), 14), tok.AccentSoft, tok.AccentText)
										v.Text(c, TruncateLabel(item.BookTitle, 16)).FontSize(11).Color(tok.TextMuted)
									})
									v.Wrap(c, item.Position).FontSize(12).Color(tok.Text)
									v.Row(c).Children(func() {
										v.Spacer(c)
										if v.Button(c, "定位原文").Small().Ghost().Clicked() && act.OnJumpReader != nil {
											act.OnJumpReader(item.AnchorID)
										}
									})
								})
							}
						})
					})

				case "backlinks":
					if len(st.Backlinks) == 0 {
						v.Column(c).Background(tok.CardAlt).Border(1, tok.Border).Radius(8).Pad(12).Children(func() {
							v.Wrap(c, "当前章节暂未被 Wiki 条目引用。").FontSize(12).Color(tok.TextMuted)
						})
						return
					}
					v.Scroll(c).Grow(1).Children(func() {
						v.Column(c).Gap(8).Children(func() {
							for i, bl := range st.Backlinks {
								item := bl
								tBg, tFg := WikiTypeBadgeColors(tok, item.PageType)
								v.Column(c.KeyInt(i)).Background(tok.Card).Border(1, tok.Border).Radius(8).PadX(12).PadY(10).Gap(6).Children(func() {
									v.Row(c).Gap(6).Items(v.Center).Children(func() {
										Pill(c, WikiTypeLabel(item.PageType), tBg, tFg)
										v.Text(c, TruncateLabel(item.Title, 18)).FontSize(12.5).Bold().Color(tok.Text)
									})
									v.Wrap(c, item.Snippet).FontSize(11.5).Color(tok.TextMuted)
									v.Row(c).Children(func() {
										v.Spacer(c)
										if v.Button(c, "打开 Wiki").Small().Secondary().Clicked() && act.OnOpenWiki != nil {
											act.OnOpenWiki(item.Slug)
										}
									})
								})
							}
						})
					})

				case "annotations":
					v.Scroll(c).Grow(1).Children(func() {
						v.Column(c).Gap(8).Children(func() {
							if len(st.Annotations) == 0 {
								v.Wrap(c, "暂无批注，在下方输入阅读心得并保存。").FontSize(12).Color(tok.TextMuted)
								return
							}
							for i, a := range st.Annotations {
								ann := a
								v.Column(c.KeyInt(i)).Background(tok.Card).Border(1, tok.Border).Radius(8).PadX(10).PadY(8).Gap(4).Children(func() {
									v.Row(c).Items(v.Center).Children(func() {
										v.Text(c, ann.CreatedAt).FontSize(10).Color(tok.TextFaint).Grow(1)
										if v.Button(c, "删除").XSmall().Ghost().Clicked() && act.OnDeleteAnnotation != nil {
											act.OnDeleteAnnotation(ann.ID)
										}
									})
									v.Wrap(c, ann.Note).FontSize(12).Color(tok.Text)
								})
							}
						})
					})
					v.Divider(c)
					v.TextField(c, &st.NewNote, "", "记下批注或疑问...")
					if v.Button(c, "保存批注").Small().FillWidth().Clicked() && act.OnAddAnnotation != nil && strings.TrimSpace(st.NewNote) != "" {
						act.OnAddAnnotation(st.NewNote)
					}

				default: // "source"
					if strings.TrimSpace(st.AnchorID) == "" {
						v.Column(c).Background(tok.CardAlt).Border(1, tok.Border).Radius(8).Pad(14).Children(func() {
							v.Wrap(c, "点击 Wiki、问答或产出中的任意 [^n] 引文角标，在此即时核对原典逐字依据。").FontSize(12).Color(tok.TextMuted)
						})
						return
					}
					statusLabel, sFg := "active", tok.Green
					if st.Status == "needs_review" {
						statusLabel, sFg = "needs_review", tok.Amber
					} else if st.Status == "missing" {
						statusLabel, sFg = "missing", tok.Red
					}
					v.Scroll(c).Grow(1).Children(func() {
						v.Column(c).Gap(10).Children(func() {
							v.Row(c).Items(v.Center).Children(func() {
								v.Text(c, statusLabel).FontSize(12).Bold().Color(sFg)
								v.Spacer(c)
								v.Text(c, TruncateLabel(st.AnchorID, 14)).FontSize(11).Mono().Color(tok.TextFaint)
							})
							v.Column(c).Background(tok.CardAlt).Border(1, tok.Border).Radius(8).Pad(12).Gap(6).Children(func() {
								v.Text(c, TruncateLabel(orDefault(st.BookTitle, "原典书目"), 24)+" · "+TruncateLabel(st.SectionTitle, 14)).FontSize(11.5).Color(tok.TextMuted)
								v.Wrap(c, "“"+orDefault(st.Excerpt, "暂无原文摘录")+"”").FontSize(12.5).Color(tok.Text)
							})
							if st.Status == "needs_review" {
								if st.OldExcerpt != "" || st.Similarity > 0 {
									v.Column(c).Border(1, tok.Border).Radius(8).Pad(10).Gap(6).Children(func() {
										if st.OldExcerpt != "" {
											v.Column(c).Background(tok.RedSoft).Radius(5).Pad(8).Children(func() {
												v.Wrap(c, "- "+st.OldExcerpt).FontSize(11.5).Color(tok.Red)
											})
										}
										v.Column(c).Background(tok.DirectBg).Radius(5).Pad(8).Children(func() {
											v.Wrap(c, "+ "+orDefault(st.Excerpt, "新版修订文本")).FontSize(11.5).Color(tok.DirectFg)
										})
									})
								}
								if v.Button(c, "确认迁移为 active").Icon(IconCheck).Small().FillWidth().Clicked() && act.OnConfirmAnchor != nil {
									act.OnConfirmAnchor(st.AnchorID)
								}
							}
							if v.Button(c, "在精读器打开").Small().Outline().FillWidth().Clicked() && act.OnJumpReader != nil {
								act.OnJumpReader(st.AnchorID)
							}
						})
					})
				}
			})
		})
	})
}

func segBtnGrow(c v.C, tok Tokens, label string, active bool) bool {
	bg := tok.CardAlt
	fg := tok.TextMuted
	if active {
		bg = tok.Card
		fg = tok.Text
	}
	rCtx := c.Key("iseg:" + label)
	r := v.Row(rCtx).Background(bg).Radius(5).PadY(5).Grow(1).Justify(v.Center).Items(v.Center).Hit(v.ID(rCtx), label).Children(func() {
		t := v.Text(c, label).FontSize(12).Color(fg)
		if active {
			t.Bold()
		}
	})
	return r.Clicked()
}
