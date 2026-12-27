package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/parser"
	"github.com/Lan-zk/ardea/internal/plugins"
)

func TestDoctorPlugins(t *testing.T) {
	root := phaseRoot(t)
	marker := filepath.Join(t.TempDir(), "runs")
	entry := library.MachineParserEntry{Command: "python3", Extensions: []string{".pdf"}, Capabilities: []string{"ocr", "layout"}, Args: []string{"-c", `import sys,json
request=json.load(open(sys.argv[-1]))
data=open(request["source_path"],"rb").read()
text="SCAN TEST" if b"/Image" in data else "Ardea Doctor Digital Sample"
with open(sys.argv[1],"a") as f: f.write(text+"\n")
json.dump(dict(protocol_version=1,blocks=[dict(kind="paragraph",locations=[dict(page_index=1)],raw_text=text)]),open(request["output_path"],"w"))`, marker}}
	path := filepath.Join(t.TempDir(), "plugins.toml")
	phaseCheck(t, library.SaveMachinePlugins(path, library.MachinePluginsConfig{Parsers: map[string]library.MachineParserEntry{"mock": entry, "missing": {Command: "ardea-nonexistent-doctor-command"}}}))
	s := phaseOpen(t, root, WithPluginsConfig(path), WithSkipAllIndexes())
	list, err := s.ListPlugins()
	phaseCheck(t, err)
	reports, err := s.DoctorPlugins(t.Context(), "", false)
	phaseCheck(t, err)
	if len(list) != 2 || len(reports) != 2 || reports[0].OK || !reports[1].OK || reports[1].Ran {
		t.Fatal(list, reports)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("static check ran plugin")
	}
	reports, err = s.DoctorPlugins(t.Context(), "mock", true)
	phaseCheck(t, err)
	data, err := os.ReadFile(marker)
	phaseCheck(t, err)
	if len(reports) != 1 || !reports[0].OK || !reports[0].DigitalOK || !reports[0].ScanOK || strings.ReplaceAll(string(data), "\r\n", "\n") != "Ardea Doctor Digital Sample\nSCAN TEST\n" {
		t.Fatal(reports, string(data))
	}
}

func TestDoctorPluginsDOCXCapabilityOnly(t *testing.T) {
	root := phaseRoot(t)
	marker := filepath.Join(t.TempDir(), "formats")
	script := `import sys, json, zipfile
marker = sys.argv[1]
request = json.load(open(sys.argv[-1]))
fmt = request["format"]
with open(marker, "a") as f:
    f.write(fmt + "\n")
if fmt != "docx":
    raise SystemExit("unexpected fixture format: " + fmt)
with zipfile.ZipFile(request["source_path"]) as z:
    xml = z.read("word/document.xml").decode("utf-8")
assert "Ardea Doctor DOCX Sample" in xml
json.dump({"protocol_version": 1, "blocks": [{"kind": "paragraph", "raw_text": "Ardea Doctor DOCX Sample"}]}, open(request["output_path"], "w"))
`
	entry := library.MachineParserEntry{
		Command: "python3", Extensions: []string{".docx"}, Capabilities: []string{"text"},
		Args: []string{"-c", script, marker},
	}
	path := filepath.Join(t.TempDir(), "plugins.toml")
	phaseCheck(t, library.SaveMachinePlugins(path, library.MachinePluginsConfig{Parsers: map[string]library.MachineParserEntry{"docx": entry}}))
	s := phaseOpen(t, root, WithPluginsConfig(path), WithSkipAllIndexes())
	reports, err := s.DoctorPlugins(t.Context(), "docx", true)
	phaseCheck(t, err)
	if len(reports) != 1 {
		t.Fatal(reports)
	}
	r := reports[0]
	if !r.OK || !r.Ran || r.ApplicableRan != 1 || r.DigitalOK || r.ScanOK || r.InstanceDigest == "" {
		t.Fatalf("unexpected DOCX report: %+v", r)
	}
	for _, c := range r.Checks {
		if c.Extension == ".pdf" || c.Name == "pdf_digital" || c.Name == "pdf_scan" {
			t.Fatalf("pure DOCX plugin ran PDF fixture: %+v", r.Checks)
		}
	}
	formats, err := os.ReadFile(marker)
	phaseCheck(t, err)
	if strings.ReplaceAll(string(formats), "\r\n", "\n") != "docx\n" {
		t.Fatalf("unexpected fixture calls: %q", formats)
	}
}

func TestParserPolicy(t *testing.T) {
	c := model.BookClassification{Profile: "academic", ParserHint: "single"}
	p := model.ParsersConfig{ByExt: map[string]string{".pdf": "extension"}, ByProfile: map[string]string{"academic": "profile"}}
	if selectParser(AddOptions{Parser: "manual"}, c, p, ".pdf", "book").ID != "manual" || selectParser(AddOptions{Parser: "auto"}, c, p, ".pdf", "book").ID != "single" {
		t.Fatal("explicit or book hint")
	}
	c.ParserHint = ""
	if selectParser(AddOptions{}, c, p, ".pdf", "book").ID != "profile" {
		t.Fatal("profile")
	}
	c.Profile = ""
	if selectParser(AddOptions{}, c, p, ".PDF", "book").ID != "extension" {
		t.Fatal("extension")
	}
}

func TestOCRFallback(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sample.pdf")
	phaseCheck(t, os.WriteFile(path, parser.DoctorPDF(true), 0600))
	s := phaseOpen(t, phaseRoot(t), WithSkipAllIndexes())
	o := parser.ParseOptions{SourcePath: path, BookID: "book", ParserHint: "pdfium"}
	policy := model.ParsersConfig{OCRParser: "mock"}
	entry := library.MachineParserEntry{Command: "python3", Extensions: []string{".pdf"}, Args: []string{"-c", `import json,sys
print('ARDEA_PROGRESS {"percent":10,"message":"running"}',flush=True)
json.dump(dict(protocol_version=1,blocks=[dict(kind="paragraph",locations=[dict(page_index=1)],raw_text="A complete page of recovered text from an optical character recognition engine.")]),open("result.json","w"))`}}
	run := func(ctx context.Context) (*model.CanonicalDocument, error) {
		return s.maybeOCR(ctx, s.Parsers, policy, o, &model.CanonicalDocument{Book: model.Book{BookID: "book"}, QualityFlags: []string{"low_text"}, Quality: &model.ParseQuality{PageCount: 1, LowTextPages: []int{1}}})
	}
	phaseCheck(t, s.RegisterManualPlugin(t.Context(), "mock", entry))
	for _, want := range []string{"--parser mock", "not authorized"} {
		d, err := run(t.Context())
		phaseCheck(t, err)
		if !strings.Contains(strings.Join(d.Warnings, " "), want) {
			t.Fatal(d)
		}
		policy.OCRFallback = "auto"
	}
	entry.AllowAuto = true
	phaseCheck(t, s.RegisterManualPlugin(t.Context(), "mock", entry))
	phaseCheck(t, s.GrantLibraryPluginAuto(t.Context(), "mock", "ocr_fallback"))
	d, err := run(t.Context())
	phaseCheck(t, err)
	if d.Revision.ParserName != "mock" {
		t.Fatal(d)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	o.ProgressFn = func(int, string) { cancel() }
	if d, err = run(ctx); d != nil || !errors.Is(err, context.Canceled) {
		t.Fatal(d, err)
	}
	entry.Args = []string{"-c", "raise SystemExit(7)"}
	phaseCheck(t, s.RegisterManualPlugin(t.Context(), "mock", entry))
	phaseCheck(t, s.GrantLibraryPluginAuto(t.Context(), "mock", "ocr_fallback"))
	d, err = run(t.Context())
	phaseCheck(t, err)
	if !strings.Contains(strings.Join(d.Warnings, " "), "exit status 7") {
		t.Fatal(d)
	}
}

func TestRouteAuthorization(t *testing.T) {
	root := phaseRoot(t)
	copied := t.TempDir()
	phaseCheck(t, os.CopyFS(copied, os.DirFS(root)))
	ctx := t.Context()
	s := phaseOpen(t, root, WithSkipAllIndexes())
	entry := library.MachineParserEntry{Command: "python3", Extensions: []string{".txt", ".custom", ".pdf"}}
	phaseCheck(t, s.RegisterManualPlugin(ctx, "mock", entry))
	routes := []parserSelection{
		selectParser(AddOptions{}, model.BookClassification{}, model.ParsersConfig{ByExt: map[string]string{"txt": "mock"}}, ".txt", "book"),
		selectParser(AddOptions{}, model.BookClassification{Profile: "scan"}, model.ParsersConfig{ByProfile: map[string]string{"scan": "mock"}}, ".txt", "book"),
		selectParser(AddOptions{}, model.BookClassification{ParserHint: "mock"}, model.ParsersConfig{}, ".txt", "book"),
		selectParser(AddOptions{Parser: "mock", FromAPI: true}, model.BookClassification{}, model.ParsersConfig{}, ".txt", "book"),
	}
	check := func(s *Service, sel parserSelection, want string) {
		t.Helper()
		p, w, err := s.resolveParser(ctx, s.Parsers, ".txt", sel)
		phaseCheck(t, err)
		if p.Name() != want || (want == "txt") != (w != "") {
			t.Fatalf("%+v: parser=%s warning=%q", sel, p.Name(), w)
		}
	}
	explicit := selectParser(AddOptions{Parser: "mock"}, model.BookClassification{}, model.ParsersConfig{}, ".txt", "book")
	check(s, explicit, "mock")
	for _, sel := range routes {
		phaseCheck(t, s.GrantLibraryPluginAuto(ctx, "mock", sel.Purpose))
		check(s, sel, "txt")
	}
	phaseCheck(t, s.SetPluginAllowAuto(ctx, "mock", true))
	for _, sel := range routes {
		check(s, sel, "mock")
	}
	other := phaseOpen(t, copied, WithSkipAllIndexes())
	check(other, routes[0], "txt")
	if _, _, err := other.resolveParser(ctx, other.Parsers, ".custom", parserSelection{ID: "auto", Purpose: "by_extension"}); err == nil || !strings.Contains(err.Error(), "not authorized") {
		t.Fatal(err)
	}
	phaseCheck(t, s.RevokeLibraryPluginAuto(ctx, "mock", "by_extension"))
	check(s, routes[0], "txt")
	check(s, routes[1], "mock")
	selected, _, err := s.resolveParser(ctx, s.Parsers, ".txt", explicit)
	phaseCheck(t, err)
	phaseCheck(t, other.SetPluginEnabled(ctx, "mock", false))
	if _, err := selected.Parse(ctx, parser.ParseOptions{}); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatal(err)
	}
	if _, _, err := s.resolveParser(ctx, s.Parsers, ".txt", explicit); err == nil {
		t.Fatal("disabled parser accepted")
	}
	reports, err := s.DoctorPlugins(ctx, "mock", true)
	phaseCheck(t, err)
	if reports[0].Ran || reports[0].OK {
		t.Fatal(reports)
	}
	entry.AllowAuto = true
	entry.Args = []string{"-V"}
	phaseCheck(t, s.RegisterManualPlugin(ctx, "mock", entry))
	check(s, routes[1], "txt")
	phaseCheck(t, s.GrantLibraryPluginAuto(ctx, "mock", "by_profile"))
	check(s, routes[1], "mock")
	entry.Processing = "remote_service"
	phaseCheck(t, s.RegisterManualPlugin(ctx, "mock", entry))
	check(s, routes[1], "txt")
	check(s, explicit, "mock")
	phaseCheck(t, s.RemovePlugin(ctx, "mock"))
	cfg, err := s.parserConfig.machine()
	phaseCheck(t, err)
	if len(cfg.AutoGrants) != 0 {
		t.Fatal(cfg.AutoGrants)
	}
}

func TestBrokenPluginRegistryKeepsBuiltins(t *testing.T) {
	root := phaseRoot(t)
	phaseCheck(t, os.WriteFile(os.Getenv("ARDEA_PLUGINS_CONFIG"), []byte("[broken"), 0600))
	s := phaseOpen(t, root)
	if !strings.Contains(strings.Join(s.LegacyPluginWarnings(), ""), "plugins.toml") {
		t.Fatal("missing warning")
	}
	path := filepath.Join(t.TempDir(), "sample.txt")
	phaseCheck(t, os.WriteFile(path, []byte("An ordinary book."), 0600))
	s.Lib.Config.Parsers.ByExt = map[string]string{".txt": "mock"}
	result, err := s.AddBook(t.Context(), path, AddOptions{})
	phaseCheck(t, err)
	if len(result.Warnings) == 0 || result.Blocks == 0 {
		t.Fatal(result)
	}
	if _, err := s.AddBook(t.Context(), path, AddOptions{Parser: "mock", Reparse: true}); err == nil {
		t.Fatal("missing explicit parser silently replaced")
	}
	before := s.Lib.Books.Books[result.BookID]
	phaseCheck(t, s.ResetBookParserHint(t.Context(), result.BookID))
	if !reflect.DeepEqual(before, s.Lib.Books.Books[result.BookID]) {
		t.Fatal("reset changed the imported classification")
	}
	phaseCheck(t, s.SetBookClassification(t.Context(), result.BookID, model.BookClassification{ParserHint: "mock", Tags: []string{"keep"}}))
	phaseCheck(t, s.ResetBookParserHint(t.Context(), result.BookID))
	b, err := s.Meta.GetBook(t.Context(), result.BookID)
	phaseCheck(t, err)
	if b.ParserHint != "" || strings.Join(b.Tags, "") != "keep" {
		t.Fatal(b)
	}
}

func TestManagedPluginUpgrade(t *testing.T) {
	root := phaseRoot(t)
	store := t.TempDir()
	t.Setenv("ARDEA_PLUGINS_DIR", store)
	path := os.Getenv("ARDEA_PLUGINS_CONFIG")
	ctx := t.Context()
	install := func(instance string) {
		phaseCheck(t, library.UpdateMachinePlugins(ctx, path, func(cfg *library.MachinePluginsConfig) error {
			cfg.Parsers["mock"] = library.MachineParserEntry{Source: "managed", Instance: instance, Digest: "digest-" + instance, Entry: "bin/ocr", Extensions: []string{".txt"}, AllowAuto: true}
			return nil
		}))
	}
	install("v1")
	s := phaseOpen(t, root, WithSkipAllIndexes())
	phaseCheck(t, s.GrantLibraryPluginAuto(ctx, "mock", "by_extension"))
	sel := parserSelection{ID: "mock", Purpose: "by_extension"}
	p, _, err := s.resolveParser(ctx, s.Parsers, ".txt", sel)
	phaseCheck(t, err)
	plugin := p.(*parser.FileBatchPlugin)
	if plugin.Command != filepath.Join(store, "installs", "v1", "bin", "ocr") || plugin.DataDir != filepath.Join(store, "data", "mock") {
		t.Fatal(plugin)
	}
	install("v2")
	p, w, err := s.resolveParser(ctx, s.Parsers, ".txt", sel)
	phaseCheck(t, err)
	if p.Name() != "txt" || !strings.Contains(w, "not authorized") {
		t.Fatal(p, w)
	}
}

func TestManagedPackageAddBook(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses /bin/sh")
	}
	t.Setenv("ARDEA_PLUGINS_DIR", "")
	s := phaseOpen(t, phaseRoot(t))
	ctx := t.Context()
	pkg := t.TempDir()
	source := filepath.Join(t.TempDir(), "book.custom")
	phaseCheck(t, os.WriteFile(source, []byte("book"), 0600))
	writePackage := func(version string) {
		manifest := fmt.Sprintf(`manifest_version=1
protocol_version=1
id="sample"
name="Sample"
version=%q
role="parser"
extensions=[".custom"]
[targets.%s-%s]
entry="parse"
`, version, runtime.GOOS, runtime.GOARCH)
		phaseCheck(t, os.WriteFile(filepath.Join(pkg, "plugin.toml"), []byte(manifest), 0600))
		script := `#!/bin/sh
set -eu
test "$1" = "--request"
test -f "$2"
echo ` + version + ` > "$ARDEA_PLUGIN_DATA_DIR/version"
echo '{"protocol_version":1,"blocks":[{"kind":"paragraph","raw_text":"Managed parser output."}]}' > result.json
`
		phaseCheck(t, os.WriteFile(filepath.Join(pkg, "parse"), []byte(script), 0600))
	}
	writePackage("v1")
	preview, err := s.InspectPluginPackage(ctx, pkg)
	phaseCheck(t, err)
	first, err := s.InstallPluginPackage(ctx, pkg, plugins.InstallOptions{})
	phaseCheck(t, err)
	if first.Digest != preview.Digest {
		t.Fatal("preview digest differs from installation")
	}
	add := func(version string) {
		t.Helper()
		r, err := s.AddBook(ctx, source, AddOptions{Parser: "sample", Reparse: true})
		phaseCheck(t, err)
		marker, err := os.ReadFile(filepath.Join(s.PluginManager().StoreDir, "data", "sample", "version"))
		phaseCheck(t, err)
		if r.Blocks != 1 || strings.TrimSpace(string(marker)) != version {
			t.Fatal(r, string(marker))
		}
		runs, err := os.ReadDir(filepath.Join(s.PluginManager().StoreDir, "runs"))
		phaseCheck(t, err)
		if len(runs) != 0 {
			t.Fatal(runs)
		}
	}
	stale, err := s.Parsers.Resolve(".custom", "sample")
	phaseCheck(t, err)
	writePackage("v2")
	add("v1")
	phaseCheck(t, s.SetPluginEnabled(ctx, "sample", false))
	if _, err := s.AddBook(ctx, source, AddOptions{Parser: "sample", Reparse: true}); err == nil {
		t.Fatal("disabled plugin executed")
	}
	_, err = s.InstallPluginPackage(ctx, pkg, plugins.InstallOptions{AllowReplace: true})
	phaseCheck(t, err)
	phaseCheck(t, s.SetPluginEnabled(ctx, "sample", true))
	if _, err := stale.Parse(ctx, parser.ParseOptions{SourcePath: source}); err == nil || !strings.Contains(err.Error(), "changed") {
		t.Fatalf("stale instance: %v", err)
	}
	add("v2")
	phaseCheck(t, s.UninstallPlugin(ctx, "sample", true))
	if _, err := s.Parsers.Resolve(".custom", "sample"); err == nil {
		t.Fatal("uninstalled plugin remains registered")
	}
}

func TestOpenCleansOnlyWithHealthyRegistry(t *testing.T) {
	t.Setenv("ARDEA_PLUGINS_DIR", "")
	root := phaseRoot(t)
	cfg := os.Getenv("ARDEA_PLUGINS_CONFIG")
	orphan := filepath.Join(filepath.Dir(cfg), "plugins-store", "installs", "inst_12345678901234567890123456789012")
	phaseCheck(t, os.MkdirAll(orphan, 0755))
	for _, data := range []string{"", "[broken", "[parsers]\n"} {
		if data != "" {
			phaseCheck(t, os.WriteFile(cfg, []byte(data), 0600))
		}
		s, err := Open(root, WithSkipAllIndexes())
		phaseCheck(t, err)
		phaseCheck(t, s.Close())
		_, err = os.Stat(orphan)
		if data == "[parsers]\n" {
			if !os.IsNotExist(err) {
				t.Fatalf("orphan remains after opening healthy registry: %v", err)
			}
		} else {
			phaseCheck(t, err)
		}
	}
}

func TestScopedParserAuthorization(t *testing.T) {
	s := phaseOpen(t, phaseRoot(t), WithSkipAllIndexes())
	ctx := t.Context()
	entry := library.MachineParserEntry{Command: "unused", AllowAuto: true, Extensions: []string{".docx", ".pdf"}}
	phaseCheck(t, s.RegisterManualPlugin(ctx, "sample", entry))
	expected := PluginGrantExpectation{ExpectedDigest: library.EffectiveDigest(entry)}
	for _, bad := range []PluginGrantExpectation{{}, {ExpectedDigest: expected.ExpectedDigest, ExpectedConfigRev: 1}, {ExpectedDigest: expected.ExpectedDigest, ExpectedTrustDigest: "old"}} {
		if err := s.GrantLibraryPluginAutoScoped(ctx, "sample", "by_extension", ".docx", bad); err == nil {
			t.Fatal("stale grant accepted")
		}
	}
	for _, tc := range []struct{ purpose, scope, other string }{{"by_extension", ".docx", ".pdf"}, {"by_profile", "academic", "fiction"}, {"book_hint", "one", "two"}} {
		phaseCheck(t, s.GrantLibraryPluginAutoScoped(ctx, "sample", tc.purpose, tc.scope, expected))
		selected, err := s.authorizedPlugin(ctx, "sample", parserSelection{Purpose: tc.purpose, Scope: tc.scope})
		phaseCheck(t, err)
		if _, err := s.authorizedPlugin(ctx, "sample", parserSelection{Purpose: tc.purpose, Scope: tc.other}); err == nil {
			t.Fatal("scope widened", tc)
		}
		phaseCheck(t, s.RevokeLibraryPluginAuto(ctx, "sample", tc.purpose))
		if _, err := selected.Parse(ctx, parser.ParseOptions{}); err == nil || !strings.Contains(err.Error(), "not authorized") {
			t.Fatalf("grant not rechecked at execution: %v", err)
		}
	}
}
