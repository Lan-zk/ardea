package parser

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/model"
)

func batchFixture(t *testing.T, script string) (*FileBatchPlugin, ParseOptions) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "private.pdf")
	if err := os.WriteFile(path, []byte("sample"), 0600); err != nil {
		t.Fatal(err)
	}
	return NewFileBatchPlugin("mock", library.MachineParserEntry{Command: "python3", Args: []string{"-c", script}, Extensions: []string{".pdf"}}), ParseOptions{SourcePath: path}
}

func TestFileBatch(t *testing.T) {
	t.Setenv("ARDEA_PLUGINS_CONFIG", filepath.Join(t.TempDir(), "plugins.toml"))
	t.Setenv("ARDEA_PLUGIN_DATA_DIR", "parent")
	t.Setenv("ARDEA_TEST_SECRET", "private")
	t.Setenv("ARDEA_TEST_ALLOWED", "public")
	p, o := batchFixture(t, `import os,json,sys
assert sys.argv[1]=="--request" and os.path.samefile("request.json",sys.argv[2])
assert json.load(open(sys.argv[2]))==dict(protocol_version=1,format="pdf",source_path="input.pdf",output_path="result.json")
data_dir = os.environ["ARDEA_PLUGIN_DATA_DIR"]
assert os.path.isabs(data_dir)
open(os.path.join(data_dir,"marker"),"w").close()
assert open("input.pdf").read()=="sample"
assert "ARDEA_TEST_SECRET" not in os.environ and os.environ["ARDEA_TEST_ALLOWED"]=="public"
print("noise"*10000,flush=True)
print("log",file=sys.stderr)
print('ARDEA_PROGRESS {"percent":42,"message":"ok"}',file=sys.stderr)
json.dump(dict(protocol_version=1,parser_name="mock",metadata=dict(title=os.getcwd()),blocks=[dict(kind="paragraph",raw_text="Hello")]),open("result.json","w"))`)
	p.EnvPass = []string{"ARDEA_TEST_ALLOWED", "ARDEA_PLUGIN_DATA_DIR"}
	p.DataDir = filepath.Join(t.TempDir(), "data")
	var events []string
	p.BeforeExec = func(ctx context.Context) (func(), error) {
		events = append(events, "acquire")
		return func() { events = append(events, "release") }, nil
	}
	called := false
	o.ProgressFn = func(n int, msg string) {
		events = append(events, "progress")
		called = n == 42 && msg == "ok"
	}
	d, err := p.Parse(t.Context(), o)
	if err != nil || !called || d.Blocks[0].RawText != "Hello" || d.Book.SourcePath != o.SourcePath {
		t.Fatal(d, called, err)
	}
	if _, err = os.Stat(d.Book.Title); !os.IsNotExist(err) {
		t.Fatal("job not removed", err)
	}
	if _, err = os.Stat(filepath.Join(p.DataDir, "marker")); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(events, []string{"acquire", "progress", "release"}) {
		t.Fatal(events)
	}
}

func TestPluginExecutionDenied(t *testing.T) {
	t.Setenv("ARDEA_PLUGINS_CONFIG", filepath.Join(t.TempDir(), "plugins.toml"))
	p, o := batchFixture(t, "raise AssertionError")
	denied := errors.New("lease denied")
	p.BeforeExec = func(context.Context) (func(), error) { return nil, denied }
	if _, err := p.Parse(t.Context(), o); !errors.Is(err, denied) {
		t.Fatal(err)
	}

	released := false
	p.BeforeExec = func(context.Context) (func(), error) {
		return func() { released = true }, nil
	}
	p.DataDir = o.SourcePath
	if _, err := p.Parse(t.Context(), o); err == nil || !strings.Contains(err.Error(), "data directory") || !released {
		t.Fatal(err, released)
	}

	enabled := false
	p.Enabled = &enabled
	if _, err := p.Parse(t.Context(), o); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatal(err)
	}
}

func TestPluginEnvNormalizesEnvPass(t *testing.T) {
	t.Setenv("ardea_test_allowed_mixed", "ok")
	t.Setenv("ardea_test_blocked_mixed", "no")
	t.Setenv("ARDEA_PLUGIN_DATA_DIR", "parent")
	env := pluginEnv([]string{"ARDEA_TEST_ALLOWED_MIXED", "ARDEA_PLUGIN_DATA_DIR"}, "")
	foundAllowed, foundBlocked := false, false
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		switch {
		case strings.EqualFold(k, "ardea_test_allowed_mixed"):
			foundAllowed = v == "ok"
		case strings.EqualFold(k, "ardea_test_blocked_mixed"), strings.EqualFold(k, "ARDEA_PLUGIN_DATA_DIR"):
			foundBlocked = true
		}
	}
	if !foundAllowed || foundBlocked {
		t.Fatalf("env pass filtering mismatch: allowed=%v blocked=%v", foundAllowed, foundBlocked)
	}
}

func TestBadResult(t *testing.T) {
	for why, script := range map[string]string{
		"256 MiB":        `open("result.json","wb").truncate((256<<20)+1)`,
		"regular":        `import os; os.symlink("input.pdf","result.json")`,
		"invalid output": `open("result.json","w").write("{}{}")`,
		"exit status 7":  `import sys;print("failed");sys.exit(7)`,
	} {
		p, o := batchFixture(t, script)
		if _, err := p.Parse(t.Context(), o); err == nil || !strings.Contains(err.Error(), why) {
			t.Fatal(why, err)
		}
	}
}

func TestPluginTree(t *testing.T) {
	for _, cancelUser := range []bool{false, true} {
		marker := filepath.Join(t.TempDir(), "escaped")
		p, o := batchFixture(t, `import subprocess,sys,time
subprocess.Popen([sys.executable,"-c","import signal,time,pathlib,sys;signal.signal(signal.SIGTERM,signal.SIG_IGN);print('ARDEA_PROGRESS {\"percent\":1,\"message\":\"ready\"}',flush=True);time.sleep(1.6);pathlib.Path(sys.argv[1]).touch()",sys.argv[1]])
time.sleep(20)`)
		p.Args = append(p.Args, marker)
		p.TimeoutSec = 1
		ctx, cancel := context.WithCancel(t.Context())
		ready := false
		o.ProgressFn = func(int, string) {
			ready = true
			if cancelUser {
				cancel()
			}
		}
		_, err := p.Parse(ctx, o)
		cancel()
		want := context.DeadlineExceeded
		if cancelUser {
			want = context.Canceled
		}
		if !errors.Is(err, want) || !ready {
			t.Fatal(ready, err)
		}
		time.Sleep(1700 * time.Millisecond)
		if _, err = os.Stat(marker); !os.IsNotExist(err) {
			t.Fatal("descendant survived", err)
		}
	}
}

func TestAssembly(t *testing.T) {
	ext := ExtractedDocument{ProtocolVersion: 1, ParserName: "mock", Metadata: ExtractedMetadata{Title: "source"}, Blocks: []ExtractedBlock{
		{Kind: model.BlockParagraph, RawText: "A B", FootnoteRefs: []string{"key"}},
		{Kind: model.BlockQuote, RawText: "quote", SectionHint: &ExtractedSectionHint{Start: true, HeadingPath: []string{"part"}}},
	}, Footnotes: []ExtractedFootnote{{Key: "key", Label: "①", RawText: "C D"}, {Key: "alone", RawText: "extra"}}}
	o := ParseOptions{BookID: "b", RevisionID: "r", TitleOverride: "override", ParserHint: "mock"}
	d, err := AssembleCanonicalDocument(&ext, o)
	if err != nil {
		t.Fatal(err)
	}
	if d.Book.Title != "override" || len(d.Sections) != 2 || d.Sections[1].Title != "part" || d.Revision.CharCount != 8 || d.Blocks[0].NormText != "AB" || d.Footnotes[0].NormText != "CD" || d.Footnotes[0].RefByBlockID != d.Blocks[0].BlockID || d.Footnotes[1].RefByBlockID != "" || len(d.Warnings) != 1 {
		t.Fatal(d)
	}
	ext.Blocks[0].FootnoteRefs = []string{"missing"}
	if _, err = AssembleCanonicalDocument(&ext, o); err == nil {
		t.Fatal("missing reference accepted")
	}
}

func TestQualityGate(t *testing.T) {
	doc := func(texts ...string) *model.CanonicalDocument {
		ext := ExtractedDocument{ProtocolVersion: 1, ParserName: "mock", Diagnostics: ExtractedDiagnostics{PageCount: 2}}
		for i, text := range texts {
			ext.Blocks = append(ext.Blocks, ExtractedBlock{Kind: model.BlockParagraph, RawText: text, Locations: []model.BlockLocation{{PageIndex: i + 1}}})
		}
		d, err := AssembleCanonicalDocument(&ext, ParseOptions{BookID: "b"})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	normal := "A healthy page should retain all the original content after OCR."
	extra := "Additional text from the scanned second page is now available."
	base := doc(normal)
	m := MeasureQuality(base, &ExtractedDiagnostics{PageCount: 2})
	if !slices.Equal(m.LowTextPages, []int{2}) || m.TextPages != 1 || !slices.Contains(base.QualityFlags, "low_text") {
		t.Fatal(m)
	}
	if ok, reason := ShouldAdoptUpgrade(base, doc(normal, extra)); !ok {
		t.Fatal(reason)
	}
	for _, candidate := range []*model.CanonicalDocument{doc(normal, strings.Repeat("�", 200)), doc(normal, strings.Repeat("same text\n", 100)), doc("x", extra+normal), doc(extra, normal), base} {
		if ok, reason := ShouldAdoptUpgrade(base, candidate); ok || reason == "" {
			t.Fatal(reason)
		}
	}
}

func TestLowTextThreshold(t *testing.T) {
	assemble := func(pages int, lowPages []int, blocks []ExtractedBlock) *model.CanonicalDocument {
		t.Helper()
		ext := ExtractedDocument{
			ProtocolVersion: 1,
			ParserName:      "mock",
			Diagnostics:     ExtractedDiagnostics{PageCount: pages, LowTextPages: lowPages},
			Blocks:          blocks,
		}
		d, err := AssembleCanonicalDocument(&ext, ParseOptions{BookID: "b", ParserHint: "mock"})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	block := func(page int, text string) ExtractedBlock {
		return ExtractedBlock{Kind: model.BlockParagraph, RawText: text, Locations: []model.BlockLocation{{PageIndex: page}}}
	}
	long := "A sufficiently long healthy page of body text for quality evaluation."
	single := assemble(1, nil, []ExtractedBlock{block(1, "scan")})
	if !slices.Contains(single.QualityFlags, "low_text") || !slices.Equal(single.Quality.LowTextPages, []int{1}) {
		t.Fatalf("single page scan: flags=%v quality=%+v", single.QualityFlags, single.Quality)
	}
	mixed := assemble(2, nil, []ExtractedBlock{block(1, long), block(2, "scan")})
	if !slices.Contains(mixed.QualityFlags, "low_text") || !slices.Equal(mixed.Quality.LowTextPages, []int{2}) {
		t.Fatalf("two page mixed: flags=%v quality=%+v", mixed.QualityFlags, mixed.Quality)
	}
	for _, pages := range []int{20, 500} {
		blocks := make([]ExtractedBlock, 0, pages-1)
		for p := 2; p <= pages; p++ {
			blocks = append(blocks, block(p, fmt.Sprintf("Page %d has a sufficiently long unique body paragraph for quality evaluation.", p)))
		}
		cover := assemble(pages, []int{1}, blocks)
		if slices.Contains(cover.QualityFlags, "low_text") || !slices.Equal(cover.Quality.LowTextPages, []int{1}) {
			t.Fatalf("%d pages with low cover: flags=%v low_pages=%v", pages, cover.QualityFlags, cover.Quality.LowTextPages)
		}
		if cover.Quality.PageCount != pages || cover.Quality.TextPages != pages-1 {
			t.Fatalf("%d pages quality=%+v", pages, cover.Quality)
		}
	}
}

func TestQualityGateRejectsReorderedOCRPage(t *testing.T) {
	pageDoc := func(blocks ...ExtractedBlock) *model.CanonicalDocument {
		t.Helper()
		ext := ExtractedDocument{ProtocolVersion: 1, ParserName: "mock", Diagnostics: ExtractedDiagnostics{PageCount: 2}, Blocks: blocks}
		d, err := AssembleCanonicalDocument(&ext, ParseOptions{BookID: "b"})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	para := func(page int, text string) ExtractedBlock {
		return ExtractedBlock{Kind: model.BlockParagraph, RawText: text, Locations: []model.BlockLocation{{PageIndex: page}}}
	}
	paragraphs := []string{
		"Alpha paragraph one discusses the earliest manuscript tradition and its scribes.",
		"Beta paragraph two explains the second stage of textual transmission.",
		"Gamma paragraph three records the marginal annotations of later readers.",
		"Delta paragraph four concludes the chapter with a summary of variants.",
	}
	var baseBlocks, reorderedBlocks []ExtractedBlock
	for _, p := range paragraphs {
		baseBlocks = append(baseBlocks, para(1, p))
	}
	for i := len(paragraphs) - 1; i >= 0; i-- {
		reorderedBlocks = append(reorderedBlocks, para(1, paragraphs[i]))
	}
	base := pageDoc(baseBlocks...)
	// OCR recovers more text but reverses the four paragraphs on the shared page.
	reordered := pageDoc(append(reorderedBlocks, para(2, "Additional scanned page text recovered by OCR in plenty of detail."))...)
	if ok, reason := ShouldAdoptUpgrade(base, reordered); ok || reason == "" {
		t.Fatalf("reordered OCR page accepted: %v", reason)
	}
}

func TestRegistryRouting(t *testing.T) {
	r := NewDefaultRegistry()
	e := library.MachineParserEntry{Extensions: []string{".pdf", ".other"}, AllowAuto: true}
	if r.Register(NewFileBatchPlugin("pdfium", e)) == nil {
		t.Fatal("reserved name")
	}
	for _, name := range []string{"a", "b"} {
		if err := r.Register(NewFileBatchPlugin(name, e)); err != nil {
			t.Fatal(err)
		}
	}
	if p, err := r.Resolve(".pdf", "auto"); err != nil || p.Name() != "pdfium" {
		t.Fatal(p, err)
	}
	if _, err := r.Resolve(".txt", "a"); err == nil {
		t.Fatal("incompatible explicit parser")
	}
	if _, err := r.Resolve(".other", "auto"); err == nil {
		t.Fatal("ambiguous parser")
	}
}

func TestDoctorPDF(t *testing.T) {
	for _, scan := range []bool{false, true} {
		path := filepath.Join(t.TempDir(), "fixture.pdf")
		if err := os.WriteFile(path, DoctorPDF(scan), 0600); err != nil {
			t.Fatal(err)
		}
		d, err := (PDFiumParser{}).Parse(t.Context(), ParseOptions{SourcePath: path})
		if err != nil {
			t.Fatal(err)
		}
		if scan && len(d.Blocks) != 0 || !scan && (len(d.Blocks) != 1 || d.Blocks[0].RawText != DoctorDigitalText || d.Blocks[0].Locations[0].PageIndex != 1) {
			t.Fatal(d)
		}
	}
}

func TestPrivateSettingsAndRedaction(t *testing.T) {
	t.Setenv("ARDEA_PLUGINS_CONFIG", filepath.Join(t.TempDir(), "plugins.toml"))
	t.Setenv("ARDEA_PLUGIN_SETTINGS_FILE", "inherited")
	const key = "fixture-only-credential"
	base := `import json,os,stat,sys
assert json.load(open(sys.argv[-1]))==dict(protocol_version=1,format="pdf",source_path="input.pdf",output_path="result.json")
path=os.environ["ARDEA_PLUGIN_SETTINGS_FILE"]
assert os.path.isabs(path) and os.path.samefile(path,"settings.json")
if os.name!="nt":
    assert stat.S_IMODE(os.stat(path).st_mode)==0o600
    assert stat.S_IMODE(os.stat(".").st_mode)==0o700
secret=json.load(open(path))["values"]["token"]
print("ARDEA_PROGRESS "+json.dumps({"percent":49,"message":secret+" message"}))
print("private stdout",secret)
print("private stderr",secret,file=sys.stderr)
`
	p, o := batchFixture(t, base+`json.dump(dict(protocol_version=1,metadata=dict(title=os.getcwd()),warnings=["warning "+secret],blocks=[dict(kind="paragraph",raw_text="prefix "+secret)],footnotes=[dict(key=secret,raw_text="note")]),open("result.json","w"))`)
	p.EnvPass = []string{"ARDEA_PLUGIN_SETTINGS_FILE"}
	p.BeginExec = func(_ context.Context, job *FileBatchPlugin) (func(), error) {
		job.HasSecrets = true
		job.SecretValues = []string{key}
		job.RuntimeSettingsJSON = []byte(`{"version":1,"values":{"token":"fixture-only-credential"}}`)
		return nil, nil
	}
	var progress string
	o.ProgressFn = func(n int, msg string) {
		if n == 49 {
			progress = msg
		}
	}
	d, err := p.Parse(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	if p.RuntimeSettingsJSON != nil || p.HasSecrets || p.SecretValues != nil {
		t.Fatal("shared parser retained credentials")
	}
	if progress == "" || strings.Contains(progress, "message") || strings.Contains(progress, key) {
		t.Fatal("unsafe progress")
	}
	if _, err := os.Stat(d.Book.Title); !os.IsNotExist(err) {
		t.Fatal("job not removed")
	}
	if d.Warnings[0] != "warning [REDACTED]" || strings.Contains(fmt.Sprint(d), key) || d.Blocks[0].RawText != "prefix [REDACTED]" {
		t.Fatal("unsafe output")
	}
	for _, script := range []string{"sys.exit(3)", `json.dump(dict(protocol_version=1,blocks=[dict(kind=secret)]),open("result.json","w"))`} {
		p.Args[1] = base + script
		if _, err := p.Parse(t.Context(), o); err == nil || strings.Contains(err.Error(), key) || strings.Contains(err.Error(), "private std") {
			t.Fatal("unsafe error")
		}
	}
	p.BeginExec = nil
	p.Args[1] = `import os,json
assert "ARDEA_PLUGIN_SETTINGS_FILE" not in os.environ
json.dump(dict(protocol_version=1,blocks=[dict(kind="paragraph",raw_text="ok")]),open("result.json","w"))`
	if _, err := p.Parse(t.Context(), o); err != nil {
		t.Fatal(err)
	}
}
