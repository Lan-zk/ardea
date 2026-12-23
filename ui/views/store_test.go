package views

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/vivaui/viva/gfx"
)

func TestFormatMessageMarkdownWithCitations(t *testing.T) {
	msg := ThreadMessage{
		ID:    "m1",
		Role:  "assistant",
		Text:  "结论甲[^a_existing]与结论乙[^a_missing]，以及[^qref_1]。\n\n[^a_existing]: 已有定义不应重复",
		Cites: []string{"a_existing", "a_missing", "a_missing"},
		QueryRefs: []QueryRef{
			{
				QRefID:      "qref_1",
				SectionPath: []string{"第二章", "第三节"},
				PageLabel:   "p. 42",
				Exact:       "原典精确引文",
			},
		},
	}
	lookup := func(id string) (string, string, string, bool) {
		switch id {
		case "a_missing":
			return "理想国", "卷四", "正义即各司其职", true
		default:
			return "", "", "", false
		}
	}
	got := FormatMessageMarkdownWithCitations(msg, lookup)
	if strings.Count(got, "[^a_existing]:") != 1 {
		t.Fatalf("existing footnote duplicated:\n%s", got)
	}
	if strings.Count(got, "[^a_missing]:") != 1 || !strings.Contains(got, "《理想国》 — 卷四 — \"正义即各司其职\"") {
		t.Fatalf("missing anchor footnote not formatted cleanly:\n%s", got)
	}
	if strings.Count(got, "[^qref_1]:") != 1 || !strings.Contains(got, "第二章 / 第三节 (p. 42) — \"原典精确引文\"") {
		t.Fatalf("qref footnote not appended cleanly:\n%s", got)
	}
}

func TestExportThreadMarkdownAndFile(t *testing.T) {
	th := Thread{
		ID:        "thr_exp",
		Title:     "原典专题对照",
		Pinned:    true,
		UpdatedAt: "2026-12-22 11:30:00",
		Messages: []ThreadMessage{
			{ID: "u1", Role: "user", Text: "核心争议是什么？", ScopeSummary: "书目：理想国", CreatedAt: "2026-12-22 11:29:00"},
			{
				ID:        "a1",
				Role:      "assistant",
				Model:     "test-model",
				Text:      "参见[^a_1]与[^a_1]。",
				Cites:     []string{"a_1"},
				QueryRefs: []QueryRef{{QRefID: "qref_9", SectionPath: []string{"第一章"}, Exact: "示例段落"}},
				CreatedAt: "2026-12-22 11:30:00",
			},
		},
	}
	lookup := func(id string) (string, string, string, bool) {
		if id == "a_1" {
			return "尼各马可伦理学", "卷一", "善是一切事物所追求的目的", true
		}
		return "", "", "", false
	}
	outPath := filepath.Join(t.TempDir(), "export", "threads", "test.md")
	if err := ExportThreadFile(th, outPath, lookup); err != nil {
		t.Fatalf("ExportThreadFile: %v", err)
	}
	raw, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read exported file: %v", err)
	}
	md := string(raw)
	for _, want := range []string{
		"# 原典专题对照",
		"状态：已置顶",
		"## 提问 1",
		"*范围：书目：理想国*",
		"### 回答 1（test-model · 2026-12-22 11:30:00）",
		"## 原典引文汇总",
		"[^a_1]: 《尼各马可伦理学》 — 卷一 — \"善是一切事物所追求的目的\"",
		"[^qref_9]: 第一章 — \"示例段落\"",
	} {
		if !strings.Contains(md, want) {
			t.Fatalf("exported markdown missing %q:\n%s", want, md)
		}
	}
	if strings.Count(md, "[^a_1]:") != 1 {
		t.Fatalf("expected deduplicated citation summary:\n%s", md)
	}
}

func TestIconSettingsIsClosedGearDistinctFromSun(t *testing.T) {
	if reflect.DeepEqual(IconSettings.Commands, IconSun.Commands) {
		t.Fatal("IconSettings must not match IconSun")
	}
	hasClose := false
	wantClose := gfx.ClosePath().Kind
	for _, cmd := range IconSettings.Commands {
		if cmd.Kind == wantClose {
			hasClose = true
			break
		}
	}
	if !hasClose {
		t.Fatal("expected IconSettings to contain a closed cogwheel contour")
	}
}

func TestExportAnnotationsAndWikiMarkdown(t *testing.T) {
	dir := t.TempDir()
	wikiPath := filepath.Join(dir, "wiki", "test-note.md")
	if err := ExportWikiMarkdownFile("正义与德性", "justice", "正文内容。", wikiPath); err != nil {
		t.Fatalf("ExportWikiMarkdownFile: %v", err)
	}
	wRaw, err := os.ReadFile(wikiPath)
	if err != nil || !strings.Contains(string(wRaw), "# 正义与德性") || !strings.Contains(string(wRaw), "正文内容。") {
		t.Fatalf("unexpected exported wiki file: err=%v body=%s", err, string(wRaw))
	}

	annPath := filepath.Join(dir, "annotations", "all.md")
	anns := []Annotation{
		{ID: "a1", BookID: "b1", Quote: "原典摘录", Note: "我的批注", CreatedAt: "2026-12-22 15:00:00"},
	}
	if err := ExportAnnotationsFile("全书库阅读批注", anns, map[string]string{"b1": "理想国"}, annPath); err != nil {
		t.Fatalf("ExportAnnotationsFile: %v", err)
	}
	aRaw, err := os.ReadFile(annPath)
	if err != nil {
		t.Fatalf("read annotations export: %v", err)
	}
	md := string(aRaw)
	for _, want := range []string{"# 全书库阅读批注", "《理想国》", "> 原典摘录", "我的批注"} {
		if !strings.Contains(md, want) {
			t.Fatalf("exported annotations missing %q:\n%s", want, md)
		}
	}
}
