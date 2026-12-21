package service

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Lan-zk/ardea/internal/anchor"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/parser"
	"github.com/Lan-zk/ardea/internal/plugins"
	"github.com/Lan-zk/ardea/internal/storage"
	"github.com/Lan-zk/ardea/internal/workspace"
)

func pluginZip(t *testing.T, path string, files map[string][]byte) {
	t.Helper()
	f, err := os.Create(path)
	phaseCheck(t, err)
	z := zip.NewWriter(f)
	for name, data := range files {
		h := &zip.FileHeader{Name: name, Method: zip.Deflate}
		if strings.HasPrefix(name, "bin/") {
			h.SetMode(0755)
		}
		w, err := z.CreateHeader(h)
		phaseCheck(t, err)
		_, err = w.Write(data)
		phaseCheck(t, err)
	}
	phaseCheck(t, z.Close())
	phaseCheck(t, f.Close())
}

func TestMultilingualPluginLifecycle(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Python entry requires POSIX shebang support")
	}
	root := phaseRoot(t) // Sets ARDEA_PLUGINS_CONFIG to a temporary plugins.toml.
	dir := t.TempDir()
	t.Setenv("ARDEA_PLUGINS_DIR", filepath.Join(dir, "store"))
	s := phaseOpen(t, root)
	ctx := t.Context()
	target := runtime.GOOS + "-" + runtime.GOARCH
	entry := "bin/" + target + "/parser"
	read := func(path string) []byte {
		t.Helper()
		b, err := os.ReadFile(path)
		phaseCheck(t, err)
		return b
	}
	install := func(manifest string, exe []byte, replace bool) *plugins.InstallResult {
		t.Helper()
		path := filepath.Join(dir, "parser.ardea-plugin")
		pluginZip(t, path, map[string][]byte{"plugin.toml": []byte(manifest), entry: exe})
		r, err := s.InstallPluginPackage(ctx, path, plugins.InstallOptions{AllowReplace: replace})
		phaseCheck(t, err)
		return r
	}
	status := func(id string) PluginStatus {
		t.Helper()
		list, err := s.ListPlugins()
		phaseCheck(t, err)
		if len(list) != 1 || list[0].ID != id || !list[0].Enabled {
			t.Fatalf("unexpected registry: %+v", list)
		}
		return list[0]
	}
	store := s.PluginManager().StoreDir
	doctor := func(id, want, state string) {
		t.Helper()
		st := status(id)
		if st.AllowAuto {
			t.Fatal("auto enabled on install")
		}
		reports, err := s.DoctorPlugins(ctx, id, true)
		phaseCheck(t, err)
		if len(reports) != 1 || !reports[0].OK || reports[0].ApplicableRan != 1 {
			t.Fatalf("doctor: %+v", reports)
		}
		passed := false
		for _, c := range reports[0].Checks {
			if c.Name == want && c.Status == "pass" {
				passed = true
			}
			if want == "docx" && c.Extension == ".pdf" {
				t.Fatal(c)
			}
		}
		if !passed || reports[0].ScanOK != (want == "pdf_scan") {
			t.Fatalf("checks: %+v", reports)
		}
		if got := strings.TrimSpace(string(read(filepath.Join(store, "data", id, "state.json")))); got != state {
			t.Fatal(got)
		}
		if _, err := os.Stat(filepath.Join(store, "installs", st.Instance, "state.json")); !os.IsNotExist(err) {
			t.Fatalf("state in install directory: %v", err)
		}
	}
	uninstall := func(id string, purge bool) {
		t.Helper()
		phaseCheck(t, s.UninstallPlugin(ctx, id, purge))
		entries, err := os.ReadDir(filepath.Join(store, "installs"))
		phaseCheck(t, err)
		if len(entries) != 0 {
			t.Fatal(entries)
		}
		data := filepath.Join(store, "data", id)
		if purge {
			if _, err := os.Stat(data); !os.IsNotExist(err) {
				t.Fatalf("data retained: %v", err)
			}
		} else {
			read(filepath.Join(data, "state.json"))
		}
	}

	// Exercise the shipped Go manifest and a native, CGO-free binary.
	src := "../../plugins/parser-docx-go"
	bin := filepath.Join(dir, "parser")
	cmd := exec.CommandContext(ctx, "go", "build", "-o", bin, src)
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	exe := read(bin)
	manifest := string(read(filepath.Join(src, "plugin.toml")))
	first := install(manifest, exe, false)
	const id = "docx-go"
	doctor(id, "docx", `{"blocks":2}`)
	// Keep the Doctor package relationships and content types, replacing only its body.
	data := parser.DoctorDOCX()
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	phaseCheck(t, err)
	files := map[string][]byte{}
	for _, f := range z.File {
		r, err := f.Open()
		phaseCheck(t, err)
		var b bytes.Buffer
		_, err = b.ReadFrom(r)
		phaseCheck(t, err)
		phaseCheck(t, r.Close())
		files[f.Name] = bytes.Replace(b.Bytes(), []byte("<w:body>"), []byte(`<w:body><w:p><w:pPr><w:pStyle w:val="Heading1"/></w:pPr><w:r><w:t>Ornithology</w:t></w:r></w:p>`), 1)
	}
	book := filepath.Join(dir, "notes.docx")
	pluginZip(t, book, files)
	res, err := s.AddBook(ctx, book, AddOptions{Parser: id})
	phaseCheck(t, err)
	secs, err := s.Meta.ListSections(ctx, res.BookID, res.RevisionID)
	phaseCheck(t, err)
	if len(secs) != 1 || secs[0].Title != "Ornithology" {
		t.Fatal(secs)
	}
	blocks, err := s.Meta.ListSectionBlocks(ctx, secs[0].SectionID)
	phaseCheck(t, err)
	if len(blocks) != 3 || blocks[0].Kind != model.BlockHeading || blocks[1].Kind != model.BlockParagraph || blocks[1].RawText != parser.DoctorDOCXText {
		t.Fatal(blocks)
	}
	for _, q := range []string{"Ornithology", "Doctor"} {
		hits, err := s.Search(ctx, storage.SearchQuery{Query: q, Mode: storage.SearchLexical})
		phaseCheck(t, err)
		if len(hits) == 0 || hits[0].SectionID != secs[0].SectionID {
			t.Fatal(q, hits)
		}
	}
	phaseCheck(t, s.SetPluginAllowAuto(ctx, id, true))
	phaseCheck(t, s.GrantLibraryPluginAuto(ctx, id, "by_extension"))
	if !status(id).LibraryGranted {
		t.Fatal("grant missing")
	}
	upgraded := strings.Replace(manifest, "0.1.0", "0.2.0", 1)
	next := install(upgraded, exe, true)
	if st := status(id); next.Digest == first.Digest || st.Version != "0.2.0" || !st.AllowAuto || st.LibraryGranted {
		t.Fatal(st)
	}
	cfg, err := s.parserConfig.machine()
	phaseCheck(t, err)
	if len(cfg.AutoGrants) != 0 {
		t.Fatalf("stale grants: %+v", cfg.AutoGrants)
	}
	uninstall(id, false)
	install(upgraded, exe, false)
	uninstall(id, true)

	// Use the same manager, registry, library and package layout for Python.

	scanManifest := fmt.Sprintf(`manifest_version=1
protocol_version=1
id="scan-python"
name="Bitmap OCR"
version="0.1.0"
role="parser"
extensions=[".pdf"]
capabilities=["ocr"]
processing="local"
[targets.%s]
entry=%q
`, target, entry)
	install(scanManifest, read("../../plugins/testdata/scan_parser.py"), false)
	doctor("scan-python", "pdf_scan", `{"width": 9}`)
	verifyScanUpgrade(t, s, dir)
	uninstall("scan-python", true)
}

// The invisible partial text layer gives PDFium a real passage to annotate.
// The complete text is present only in the scan.
func annotatedScan(t *testing.T) []byte {
	t.Helper()
	_, image, ok := bytes.Cut(parser.DoctorPDF(true), []byte("5 0 obj\n"))
	if !ok {
		t.Fatal("missing scan object")
	}
	image, _, _ = bytes.Cut(image, []byte("\nendobj"))
	content := "q 432 0 0 42 72 400 cm /Scan Do Q BT /F1 24 Tf 3 Tr 72 400 Td (SCAN) Tj ET"
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /XObject << /Scan 5 0 R >> /Font << /F1 6 0 R >> >> /Contents 4 0 R >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(content), content), string(image),
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
	}
	var pdf, xref bytes.Buffer
	pdf.WriteString("%PDF-1.4\n")
	for i, obj := range objects {
		fmt.Fprintf(&xref, "%010d 00000 n \n", pdf.Len())
		fmt.Fprintf(&pdf, "%d 0 obj\n%s\nendobj\n", i+1, obj)
	}
	fmt.Fprintf(&pdf, "xref\n0 7\n0000000000 65535 f \n%strailer\n<< /Size 7 /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", xref.String(), pdf.Len())
	return pdf.Bytes()
}

func verifyScanUpgrade(t *testing.T, s *Service, dir string) {
	t.Helper()
	ctx := t.Context()
	path := filepath.Join(dir, "scan.pdf")
	phaseCheck(t, os.WriteFile(path, annotatedScan(t), 0600))
	res, err := s.AddBook(ctx, path, AddOptions{Parser: "pdfium"})
	phaseCheck(t, err)
	id := res.BookID
	base, err := readDocument(s.Lib.DocIRPath(id, res.RevisionID))
	phaseCheck(t, err)
	if base.Revision.ParserName != "pdfium" || len(base.Sections) != 1 || documentText(base) != "SCAN" {
		t.Fatal(documentText(base), base.Sections)
	}
	sec := base.Sections[0].SectionID
	a, err := anchor.MintAnchor(base, sec, "SCAN")
	phaseCheck(t, err)
	notes := []workspace.Annotation{
		{ID: "line", BookID: id, Scope: workspace.AnnotationScopeAnchor, Anchor: a, Note: "line note"},
		{ID: "section", BookID: id, Scope: workspace.AnnotationScopeSection, SectionID: sec, Note: "section note", Original: &workspace.AnnotationOriginal{RevisionID: res.RevisionID, Quote: "SCAN"}},
	}
	phaseCheck(t, workspace.SaveBookAnnotations(s.Lib.Root, id, notes))
	preview := func() *OCRUpgradePreview {
		p, err := s.PreviewBookOCR(ctx, id, "scan-python", true)
		phaseCheck(t, err)
		if !p.QualityOK || p.ExactAnchors != 1 || p.UnmappedSectionAnnotations != 1 || !p.RequiresConfirmation || documentText(p.CandidateDoc) != "SCAN TEST" {
			t.Fatalf("preview: %+v", p)
		}
		return p
	}
	old := preview()
	notes[1].Note = "concurrent edit"
	phaseCheck(t, workspace.SaveBookAnnotations(s.Lib.Root, id, notes))
	if _, err := s.CommitBookOCR(ctx, old, false); !errors.Is(err, ErrConcurrentBookMutation) {
		t.Fatalf("stale preview: %v", err)
	}
	fresh := preview()
	if fresh.BaseRevID != res.RevisionID || fresh.AssetSnapshotDigest == old.AssetSnapshotDigest {
		t.Fatal("unexpected base or snapshot")
	}
	result, err := s.CommitBookOCR(ctx, fresh, false)
	phaseCheck(t, err)
	state, err := loadRevisions(s.Lib)
	phaseCheck(t, err)
	if result.RevisionID == res.RevisionID || state.Books[id].ActiveRev != result.RevisionID {
		t.Fatal(result)
	}
	saved, err := workspace.LoadBookAnnotations(s.Lib.Root, id)
	phaseCheck(t, err)
	if len(saved) != 2 {
		t.Fatal(saved)
	}
	byID := map[string]workspace.Annotation{}
	for _, n := range saved {
		byID[n.ID] = n
	}
	line, section := byID["line"], byID["section"]
	if line.Note != "line note" || line.Anchor == nil || line.Anchor.Status != model.AnchorActive || line.Anchor.RevisionID != result.RevisionID || line.Anchor.Exact != a.Exact || line.Anchor.SectionID == sec {
		t.Fatalf("anchor: %+v", line.Anchor)
	}
	if section.Note != "concurrent edit" || section.SectionID != sec || section.Original == nil || section.Original.RevisionID != res.RevisionID {
		t.Fatal(section)
	}
}
