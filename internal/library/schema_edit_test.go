package library_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/model"
)

func TestSchemaAndPromptEditLifecycle(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "lib")
	if _, err := library.Init(dir); err != nil {
		t.Fatalf("library.Init: %v", err)
	}

	// Custom page type roundtrip & delete
	pt := model.PageTypeSchema{
		Type:        "methodology",
		Directory:   "methods",
		Description: "研究方法论与批判路径",
		Sections:    []string{"核心思路", "代表论证"},
		PromptFile:  "s4_compile.md",
	}
	if err := library.SavePageType(dir, pt); err != nil {
		t.Fatalf("SavePageType: %v", err)
	}
	if err := library.SavePageType(dir, model.PageTypeSchema{Type: "../bad"}); err == nil {
		t.Fatalf("expected invalid type name to fail")
	}

	// Prompt save & validation
	if err := library.SavePrompt(dir, "custom.md", "# Custom Prompt\nDo good."); err != nil {
		t.Fatalf("SavePrompt: %v", err)
	}
	if err := library.SavePrompt(dir, "../escape.md", "bad"); err == nil {
		t.Fatalf("expected path traversal prompt name to fail")
	}

	// Wiki rules save
	rules := model.SchemaWikiConfig{
		Version:              1,
		RequireAnchorInClaim: false,
		MaxCardsPerPage:      18,
		EpistemicLabels:      []string{"直接引用", "推论"},
		StanceValues:         []string{"endorse", "refute"},
	}
	if err := library.SaveSchemaWiki(dir, rules); err != nil {
		t.Fatalf("SaveSchemaWiki: %v", err)
	}

	lib, err := library.Open(dir)
	if err != nil {
		t.Fatalf("library.Open: %v", err)
	}
	gotPT, ok := lib.PageTypes["methodology"]
	if !ok || gotPT.Directory != "methods" || len(gotPT.Sections) != 2 {
		t.Fatalf("reloaded PageType mismatch: %+v ok=%v", gotPT, ok)
	}
	if lib.Prompts["custom.md"] != "# Custom Prompt\nDo good." {
		t.Fatalf("reloaded Prompt mismatch: %q", lib.Prompts["custom.md"])
	}
	if lib.WikiRules.MaxCardsPerPage != 18 || lib.WikiRules.RequireAnchorInClaim {
		t.Fatalf("reloaded WikiRules mismatch: %+v", lib.WikiRules)
	}

	// Delete custom page type
	if err := library.DeletePageType(dir, "methodology"); err != nil {
		t.Fatalf("DeletePageType: %v", err)
	}
	lib2, err := library.Open(dir)
	if err != nil {
		t.Fatalf("library.Open after delete: %v", err)
	}
	if _, exists := lib2.PageTypes["methodology"]; exists {
		t.Fatalf("expected methodology to be deleted")
	}

	// Embedded default template
	raw, err := library.DefaultTemplate("schema/wiki.toml")
	if err != nil || !strings.Contains(string(raw), "require_anchor_in_claim") {
		t.Fatalf("DefaultTemplate failed: err=%v raw=%q", err, string(raw))
	}
}
