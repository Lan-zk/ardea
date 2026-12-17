package wiki_test

import (
	"strings"
	"testing"

	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/wiki"
)

func TestHumanSectionProtection(t *testing.T) {
	initialBody := "# 恩典\n\n## 概念界定（原文明示）\n\n原始机器生成段落[^a_11112222]。\n\n## 跨书立场与演变（跨书归纳）\n\n原始归纳内容。\n"
	rendered, err := wiki.RenderPage(model.WikiFrontmatter{
		Title:    "恩典",
		Slug:     "grace",
		PageType: "concept",
	}, initialBody)
	if err != nil {
		t.Fatalf("RenderPage: %v", err)
	}

	// Simulate user editing the first H2 section directly in Markdown.
	edited := strings.Replace(rendered, "原始机器生成段落[^a_11112222]。", "人工精修后的段落，严禁覆盖！", 1)
	existing, err := wiki.ParsePage("concepts/grace.md", edited)
	if err != nil {
		t.Fatalf("ParsePage: %v", err)
	}

	newGenerated := "# 恩典\n\n## 概念界定（原文明示）\n\n新模型覆盖段落。\n\n## 跨书立场与演变（跨书归纳）\n\n更新后的跨书归纳。\n"
	merged, humanOwned := wiki.MergePreservingHumanSections(existing, newGenerated)

	if len(humanOwned) != 1 || humanOwned[0] != "概念界定（原文明示）" {
		t.Fatalf("expected 概念界定（原文明示） to be human-owned, got %v", humanOwned)
	}
	if !strings.Contains(merged, "人工精修后的段落，严禁覆盖！") {
		t.Fatalf("human-edited paragraph was lost:\n%s", merged)
	}
	if !strings.Contains(merged, "更新后的跨书归纳。") {
		t.Fatalf("untouched section should have updated:\n%s", merged)
	}
}

func TestPreambleDuplicateH2AndFencedCodeProtection(t *testing.T) {
	initial := "原始导言内容。\n\n## 讨论\n\n第一次讨论。\n\n```markdown\n## 代码块内标题\n```\n\n## 讨论\n\n第二次讨论。\n"
	rendered, err := wiki.RenderPage(model.WikiFrontmatter{Title: "测试", Slug: "test", PageType: "topic"}, initial)
	if err != nil {
		t.Fatalf("RenderPage: %v", err)
	}
	edited := strings.Replace(rendered, "原始导言内容。", "人工精修导言。", 1)
	edited = strings.Replace(edited, "第二次讨论。", "人工精修第二次讨论。", 1)
	existing, err := wiki.ParsePage("topics/test.md", edited)
	if err != nil {
		t.Fatalf("ParsePage: %v", err)
	}
	if _, secs := wiki.SplitSections(existing.Body); len(secs) != 2 {
		t.Fatalf("expected 2 sections (skipping fenced code), got %d", len(secs))
	}
	regen := "机器导言。\n\n## 讨论\n\n机器更新第一次讨论。\n\n## 讨论\n\n机器更新第二次讨论。\n"
	merged, humanOwned := wiki.MergePreservingHumanSections(existing, regen)
	if len(humanOwned) != 2 {
		t.Fatalf("expected preamble + second duplicate H2 human-owned, got %v", humanOwned)
	}
	if !strings.Contains(merged, "人工精修导言。") || !strings.Contains(merged, "人工精修第二次讨论。") || !strings.Contains(merged, "机器更新第一次讨论。") {
		t.Fatalf("unexpected merged body:\n%s", merged)
	}
}

func TestHasHumanEdits(t *testing.T) {
	raw, err := wiki.RenderPage(model.WikiFrontmatter{Title: "T", Slug: "t", PageType: "concept"}, "导言。\n\n## 概述\n\n正文。\n")
	if err != nil {
		t.Fatal(err)
	}
	clean, err := wiki.ParsePage("concepts/t.md", raw)
	if err != nil {
		t.Fatal(err)
	}
	if wiki.HasHumanEdits(clean) {
		t.Fatal("clean machine page should not report HasHumanEdits")
	}

	editedSec, err := wiki.ParsePage("concepts/t.md", strings.Replace(raw, "正文。", "人工修改正文。", 1))
	if err != nil {
		t.Fatal(err)
	}
	if !wiki.HasHumanEdits(editedSec) {
		t.Fatal("edited section should report HasHumanEdits")
	}

	editedPre, err := wiki.ParsePage("concepts/t.md", strings.Replace(raw, "导言。", "人工修改导言。", 1))
	if err != nil {
		t.Fatal(err)
	}
	if !wiki.HasHumanEdits(editedPre) {
		t.Fatal("edited preamble should report HasHumanEdits")
	}

	addedSec, err := wiki.ParsePage("concepts/t.md", raw+"\n## 人工笔记\n\n补充。\n")
	if err != nil {
		t.Fatal(err)
	}
	if !wiki.HasHumanEdits(addedSec) {
		t.Fatal("human-added section should report HasHumanEdits")
	}
}
