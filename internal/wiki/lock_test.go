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

	// Human-added preamble on a machine page that originally had NO preamble.
	noPreRaw, err := wiki.RenderPage(model.WikiFrontmatter{Title: "NoPre", Slug: "np", PageType: "concept"}, "## 概述\n\n机器正文。\n")
	if err != nil {
		t.Fatal(err)
	}
	withHumanPre := strings.Replace(noPreRaw, "## 概述", "人工新增导言。\n\n## 概述", 1)
	pageWithPre, err := wiki.ParsePage("concepts/np.md", withHumanPre)
	if err != nil {
		t.Fatal(err)
	}
	merged, human := wiki.MergePreservingHumanSections(pageWithPre, "机器生成导言。\n\n## 概述\n\n新机器正文。\n")
	if !strings.Contains(merged, "人工新增导言。") || strings.Contains(merged, "机器生成导言。") || len(human) == 0 {
		t.Fatalf("human-added preamble not preserved: merged=%q human=%v", merged, human)
	}

	// Human-added H2 with same heading as newly generated H2 survives 2 consecutive rebuilds.
	withHumanSec := noPreRaw + "\n## 争议与反思\n\n人工独创内容。\n"
	pSec, err := wiki.ParsePage("concepts/np.md", withHumanSec)
	if err != nil {
		t.Fatal(err)
	}
	genSameHeading := "## 概述\n\n机器正文2。\n\n## 争议与反思\n\n机器同标题正文。\n"
	merged1, human1 := wiki.MergePreservingHumanSections(pSec, genSameHeading)
	if !strings.Contains(merged1, "人工独创内容。") || strings.Contains(merged1, "机器同标题正文。") || len(human1) == 0 {
		t.Fatalf("first rebuild dropped human H2: %q", merged1)
	}
	// Simulate second rebuild where section_hashes were recomputed by RenderPage and human markers restored.
	rendered2, err := wiki.RenderPage(pSec.Frontmatter, merged1)
	if err != nil {
		t.Fatal(err)
	}
	p2, err := wiki.ParsePage("concepts/np.md", rendered2)
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range human1 {
		p2.Frontmatter.SectionHashes[h] = "human"
	}
	merged2, _ := wiki.MergePreservingHumanSections(p2, genSameHeading)
	if !strings.Contains(merged2, "人工独创内容。") || strings.Contains(merged2, "机器同标题正文。") {
		t.Fatalf("second rebuild dropped human H2: %q", merged2)
	}

	// Hand-authored page with empty SectionHashes is protected.
	handAuthored, err := wiki.ParsePage("concepts/hand.md", "---\ntitle: Hand\nslug: hand\npage_type: concept\n---\n\n手工导言。\n\n## 手工节\n\n内容。\n")
	if err != nil {
		t.Fatal(err)
	}
	if !wiki.HasHumanEdits(handAuthored) {
		t.Fatal("hand-authored page with empty section_hashes must be protected")
	}
}

func TestHumanRenderRepeatedHeadings(t *testing.T) {
	raw, err := wiki.RenderPage(model.WikiFrontmatter{Slug: "mixed"}, "Intro\n## A\nFirst\n## A\nSecond\n## B\nThird")
	if err != nil {
		t.Fatal(err)
	}
	old, err := wiki.ParsePage("mixed.md", raw)
	if err != nil {
		t.Fatal(err)
	}
	old.Frontmatter.SectionHashes["B"] = "human"
	raw, err = wiki.RenderHumanEditedPage(old, old.Frontmatter, "Edited\n## A\nFirst\n## A\nRevised\n## B\nThird\n## C\nNew")
	if err != nil {
		t.Fatal(err)
	}
	got, err := wiki.ParsePage("mixed.md", raw)
	if err != nil {
		t.Fatal(err)
	}
	h := got.Frontmatter.SectionHashes
	if h["__preamble__"] != "human" || h["A"] != wiki.HashText("First") || h["A#2"] != "human" || h["B"] != "human" || h["C"] != "human" {
		t.Fatal(h)
	}
}
