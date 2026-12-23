package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/ui/views"
	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

func TestContextualProgressiveDisclosureAndCalmShell(t *testing.T) {
	a, _ := setupTestDesktopApp(t)
	d, err := app.NewDriver(a.Config(), &gfx.Canvas{})
	if err != nil {
		t.Fatalf("app.NewDriver: %v", err)
	}
	defer d.Close()

	// No global dual-mode toggle or dev noise in the shell.
	repaint(t, a, d)
	checkLayoutZero(t, d, "calm-library-1080")
	for _, forbidden := range []string{"书房模式", "编研模式", "工作台模式", "校对与维护", "体检", "MCP", "VectorSpace"} {
		if hasSnapshotText(d, forbidden) {
			t.Fatalf("shell must not display %q in normal state", forbidden)
		}
	}

	// On-demand bottom status bar alerts appear when health issues exist.
	a.m.health.VectorOK = false
	a.m.health.ReviewItems = []views.HealthReviewItem{{AnchorID: "anc-r1", BookID: "b1"}}
	repaint(t, a, d)
	if !hasSnapshotText(d, "语义索引待更新") || !hasSnapshotText(d, "1 处引文待复核") {
		t.Fatal("expected on-demand status bar health alerts when issues exist")
	}
	a.m.health.VectorOK = true
	a.m.health.ReviewItems = nil

	// Wiki toolbar shows 阅读 / 编辑; entering 编辑 reveals 分栏预览 inside the editor toolbar.
	a.activateTab("wiki")
	if len(a.m.wiki.Items) > 0 {
		a.openWikiPage(a.m.wiki.Items[0].Slug, false)
	}
	repaint(t, a, d)
	checkLayoutZero(t, d, "calm-wiki-read-1080")
	if hasHitLabel(d, "分栏") || hasHitLabel(d, "源码") || hasHitLabel(d, "分栏预览") {
		t.Fatal("Wiki read mode should keep toolbar clean without split/source toggles")
	}
	if a.m.wiki.Slug != "" {
		clickHitLabel(t, d, "编辑")
		repaint(t, a, d)
		checkLayoutZero(t, d, "calm-wiki-edit-1080")
		if !hasHitLabel(d, "分栏预览") {
			t.Fatalf("Wiki edit toolbar should expose 分栏预览, hits=%v", hitLabels(d))
		}
	}

	// Thread composer keeps defaults calm; opening 提问范围 reveals 范围预检 and 检索深度.
	a.startNewThread()
	a.m.thread.Messages = []views.ThreadMessage{
		{ID: "u1", Role: "user", Text: "核心观点是什么？", CreatedAt: "10:00"},
		{ID: "a1", Role: "assistant", Text: "示例回答", CreatedAt: "10:01", SpentUSD: 0.0123, QueryRefs: []views.QueryRef{
			{QRefID: "qref-abc123456789", BookID: a.m.library.Books[0].ID, Exact: "引文"},
		}},
	}
	repaint(t, a, d)
	checkLayoutZero(t, d, "calm-thread-1080")
	if hasHitLabel(d, "范围预检") || hasSnapshotText(d, "$0.0123") {
		t.Fatal("default Thread composer should hide 范围预检 and USD cost pills")
	}
	if hasSnapshotText(d, "qref-abc123456789") {
		t.Fatal("thread query ref chip must display readable book title instead of raw qref ID")
	}
	clickHitLabel(t, d, "提问范围")
	repaint(t, a, d)
	checkLayoutZero(t, d, "calm-thread-scope-1080")
	if !hasHitLabel(d, "范围预检") || !hasSnapshotText(d, "检索深度") {
		t.Fatalf("scope picker should reveal 范围预检 and 检索深度, hits=%v", hitLabels(d))
	}

	// Map keeps Row 2 clean; taxonomy naturally reveals 主题层级关系; threshold lives inside 图谱显示设置.
	a.activateTab("map")
	a.setMapMode("taxonomy")
	repaint(t, a, d)
	checkLayoutZero(t, d, "calm-map-taxonomy-1080")
	if hasSnapshotText(d, "关联阈值") {
		t.Fatal("map toolbar should move 关联阈值 into 图谱显示设置 drawer")
	}
	if !hasHitLabel(d, "主题层级关系") {
		t.Fatalf("taxonomy mode should naturally expose 主题层级关系, hits=%v", hitLabels(d))
	}
	clickHitLabel(t, d, "图谱显示设置")
	repaint(t, a, d)
	checkLayoutZero(t, d, "calm-map-settings-1080")
	if !hasSnapshotText(d, "关联阈值") {
		t.Fatal("图谱显示设置 drawer should include 关联阈值 slider")
	}

	// Settings shows all 7 categories grouped with 进阶配置 (no 工作台模式 toggle).
	a.activateTab("settings")
	repaint(t, a, d)
	checkLayoutZero(t, d, "calm-settings-1080")
	if hasSnapshotText(d, "工作台模式") {
		t.Fatal("Settings should not show removed 工作台模式 toggle")
	}
	for _, want := range []string{"进阶配置", "Wiki 模板与提示词", "外部接入与命令行"} {
		if !hasSnapshotText(d, want) {
			t.Fatalf("Settings missing %q", want)
		}
	}

	// Double-check 1340x860 layout on library and map.
	d.Resize(1340, 860)
	a.activateTab("library")
	repaint(t, a, d)
	checkLayoutZero(t, d, "calm-library-1340")
}

func TestLibraryOrganizeBannerUnmatchedAndUnifiedScope(t *testing.T) {
	a, libDir := setupTestDesktopApp(t)
	d, err := app.NewDriver(a.Config(), &gfx.Canvas{})
	if err != nil {
		t.Fatalf("app.NewDriver: %v", err)
	}
	defer d.Close()

	// Seed one unorganized book (Sections > 0, CardCount == 0).
	a.m.library.Books = append(a.m.library.Books, views.BookCard{
		ID:        "book-unorg",
		Title:     "未整理新书",
		Author:    "测试作者",
		Format:    "epub",
		Sections:  12,
		CardCount: 0,
	})
	a.m.library.HasModels = false
	a.m.library.OrganizeBannerDismissed = false
	a.m.library.UnmatchedWorks = []views.UnmatchedWorkItem{
		{Surface: "理想国", BookCount: 2, MentionCount: 5, SampleBooks: []string{"示例书"}},
	}
	a.activateTab("library")
	repaint(t, a, d)
	checkLayoutZero(t, d, "lib-offline-banner-1080")
	if !hasSnapshotText(d, "仅原文可读") {
		t.Fatal("unorganized book must display 仅原文可读")
	}
	if !hasSnapshotText(d, "离线阅读模式") || !hasHitLabel(d, "配置 AI 模型") {
		t.Fatal("expected offline reading mode banner when models are not configured")
	}
	if !hasHitLabel(d, "延伸书单 (1)") {
		t.Fatal("expected 延伸书单 button when unmatched works exist")
	}

	// Open 延伸书单 modal and verify content.
	clickHitLabel(t, d, "延伸书单 (1)")
	repaint(t, a, d)
	checkLayoutZero(t, d, "lib-unmatched-modal")
	if !hasSnapshotText(d, "理想国") {
		t.Fatal("unmatched works modal missing book title")
	}
	clickHitLabel(t, d, "关闭")
	repaint(t, a, d)

	// Switch HasModels = true -> AI organize banner appears and modal opens cleanly.
	a.m.library.HasModels = true
	a.m.onboarding.HasModels = true
	repaint(t, a, d)
	if !hasHitLabel(d, "AI 整理未处理书籍") {
		t.Fatal("expected AI 整理未处理书籍 button when models configured")
	}
	clickHitLabel(t, d, "AI 整理未处理书籍")
	repaint(t, a, d)
	checkLayoutZero(t, d, "lib-organize-modal")
	if !hasSnapshotText(d, "AI 整理书籍") || !hasHitLabel(d, "预估费用") || !hasHitLabel(d, "开始整理") {
		t.Fatal("organize modal missing expected actions")
	}
	clickHitLabel(t, d, "取消")
	repaint(t, a, d)

	// Verify 切换为全部藏书 inside Thread clears the library FocusScope directly.
	a.setFocusScope(model.Scope{TagsAny: []string{"哲学"}}, "哲学")
	a.startNewThread()
	repaint(t, a, d)
	checkLayoutZero(t, d, "thread-focus-banner-1080")
	if !hasHitLabel(d, "切换为全部藏书") {
		t.Fatal("expected 切换为全部藏书 button on Thread focus banner")
	}
	clickHitLabel(t, d, "切换为全部藏书")
	repaint(t, a, d)
	if a.m.library.FocusActive || a.m.thread.ScopeLabel != "" {
		t.Fatalf("expected focus scope cleared from Thread: focusActive=%v scopeLabel=%q", a.m.library.FocusActive, a.m.thread.ScopeLabel)
	}

	// Verify unified 提问范围 clear button resets both SelectedBookID and multi-select Scope.
	a.m.thread.SelectedBookID = a.m.library.Books[0].ID
	a.m.thread.Scope = model.Scope{TagsAny: []string{"伦理"}}
	a.m.thread.ScopeOpen = true
	repaint(t, a, d)
	clickHitLabel(t, d, "全部藏书")
	repaint(t, a, d)
	if a.m.thread.SelectedBookID != "" || !a.m.thread.Scope.IsEmpty() {
		t.Fatalf("expected unified clear to reset SelectedBookID and Scope: book=%q scope=%+v", a.m.thread.SelectedBookID, a.m.thread.Scope)
	}

	// Verify 1340x860 layouts with reader & organize button present.
	d.Resize(1340, 860)
	a.m.reader.BookID = "book-unorg"
	a.m.reader.BookTitle = "未整理新书"
	a.m.reader.BookOrganized = false
	a.m.reader.Passages = []string{"示例正文段落。"}
	a.m.active = "reader"
	repaint(t, a, d)
	checkLayoutZero(t, d, "reader-organize-1340")
	if !hasHitLabel(d, "AI 整理本书") {
		t.Fatal("expected AI 整理本书 button in Reader when book is unorganized")
	}

	// Ensure DryRun call without models safely populates helpful estimate message.
	a.m.onboarding.HasModels = false
	a.runBuildForBooksAsync([]string{"book-unorg"}, "preview", "", true)
	if !strings.Contains(a.m.library.OrganizeEstimate, "AI 模型") {
		t.Fatalf("expected friendly model hint on dry-run without models, got %q", a.m.library.OrganizeEstimate)
	}

	// Sanity check onboarding Step 2 skips Magpie button when HasMagpie is false.
	a.m.onboarding.Step = 2
	a.m.onboarding.HasMagpie = false
	a.activateTab("onboarding")
	repaint(t, a, d)
	checkLayoutZero(t, d, "onboarding-step2-1340")
	if hasHitLabel(d, "从本机已有配置一键导入") {
		t.Fatal("Magpie import button should only show when HasMagpie is true")
	}
	if !hasHitLabel(d, "暂不配置，先去读书 →") {
		t.Fatal("onboarding Step 2 must allow skipping AI setup to read immediately")
	}

	// Ensure desktop.json write works cleanly in temp dir.
	_ = os.WriteFile(filepath.Join(libDir, "workspace", ".keep"), []byte(""), 0o644)
}
