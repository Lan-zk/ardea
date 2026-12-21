package views

import (
	"strings"
	"testing"
)

func TestPreprocessArdeaMarkdown(t *testing.T) {
	src := `---
slug: liberty
page_type: concept
---

## 核心定义

密尔提出伤害原则[^anc-1]，并与[[topics/politics|政治哲学]]交互[^anc-2]。重复引用[^anc-1]。

> [!gap] 覆盖缺失
> 当前尚未收录卢梭原典。

` + "```go\n// retain [[raw]] and [^anc-9] inside code\nfunc ok() {}\n```\n\n行内代码 `[[raw]] [^anc-9]` 也保持原样。\n\n[^anc-1]: 原始锚点 1\n"

	out, cites := PreprocessArdeaMarkdown(src)

	if strings.Contains(out, "page_type: concept") {
		t.Fatalf("expected frontmatter stripped, got:\n%s", out)
	}
	if len(cites) != 2 || cites[0] != "anc-1" || cites[1] != "anc-2" {
		t.Fatalf("unexpected extracted cites: %v", cites)
	}
	if !strings.Contains(out, `[[1]](https://ardea.local/cite/anc-1)`) || !strings.Contains(out, `[[2]](https://ardea.local/cite/anc-2)`) {
		t.Fatalf("expected numbered cite links, got:\n%s", out)
	}
	if !strings.Contains(out, `[政治哲学](https://ardea.local/wiki/topics%2Fpolitics)`) {
		t.Fatalf("expected wikilink converted, got:\n%s", out)
	}
	if !strings.Contains(out, `> **库中空白 · 覆盖缺失**`) {
		t.Fatalf("expected callout localized, got:\n%s", out)
	}
	if !strings.Contains(out, "// retain [[raw]] and [^anc-9] inside code") {
		t.Fatalf("expected fenced code untouched, got:\n%s", out)
	}
	if !strings.Contains(out, "`[[raw]] [^anc-9]`") {
		t.Fatalf("expected inline code untouched, got:\n%s", out)
	}
	if strings.Contains(out, "[^anc-1]: 原始锚点 1") {
		t.Fatalf("expected footnote definition line stripped, got:\n%s", out)
	}
}

func TestPreprocessArdeaMarkdownWithMap(t *testing.T) {
	out, cites := PreprocessArdeaMarkdownWithMap("第一句[^1]，第二句[^2]。", map[string]string{
		"1": "a_real_1",
		"2": "a_real_2",
	})
	if len(cites) != 2 || cites[0] != "a_real_1" || cites[1] != "a_real_2" {
		t.Fatalf("unexpected mapped cites: %v", cites)
	}
	if !strings.Contains(out, `[[1]](https://ardea.local/cite/a_real_1)`) || !strings.Contains(out, `[[2]](https://ardea.local/cite/a_real_2)`) {
		t.Fatalf("expected mapped https://ardea.local/cite links, got:\n%s", out)
	}
}
