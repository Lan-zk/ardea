package service

import (
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/parser"
	"github.com/Lan-zk/ardea/internal/plugins"
)

const configurableManifest = `manifest_version=2
protocol_version=1
id="settings-e2e"
name="Settings E2E"
version="1.0.0"
role="parser"
extensions=[".docx",".txt"]
capabilities=["text"]
processing="remote_service"
[targets.%s]
entry=%q

[[settings]]
key="mode"
type="select"
label="Mode"
required=true
default="remote_service"
options=[
 {value="offline",label="Offline",processing="local"},
 {value="local_service",label="Local",processing="local_service"},
 {value="remote_service",label="Remote",processing="remote_service"}
]
[[settings]]
key="endpoint"
type="url"
label="Endpoint"
required=true
show_when={key="mode",values=["local_service","remote_service"]}
[[settings]]
key="api_key"
type="secret"
label="Token"
required=true
show_when={key="mode",values=["local_service","remote_service"]}
[[settings]]
key="threads"
type="int"
label="Threads"
required=true
min=1
max=8
[[settings]]
key="dict_path"
type="path"
path_kind="file"
label="Dictionary"
required=true
show_when={key="mode",values=["offline"]}
`

// Check the wire format independently of the host's Go types. Record starts
// before opening either file so a failed launch cannot look like a refusal.
const configurableParser = `#!/usr/bin/env python3
import json, os, ssl, sys, urllib.request
from pathlib import Path

data = Path(os.environ["ARDEA_PLUGIN_DATA_DIR"])
with (data / "starts").open("a") as f:
    f.write("x")
assert sys.argv[1] == "--request"
request = Path(sys.argv[2])
r = json.loads(request.read_bytes())
assert request.name == "request.json" and r["format"] in ("docx", "txt")
assert r == dict(protocol_version=1, format=r["format"], source_path=Path(r["source_path"]).name, output_path="result.json")
assert Path(r["source_path"]).is_file()
path = Path(os.environ["ARDEA_PLUGIN_SETTINGS_FILE"])
assert path.parent == request.parent and path.stat().st_mode & 0o777 == 0o600
settings = json.loads(path.read_bytes())
v = settings["values"]
assert settings == dict(version=1, values=v) and type(v["threads"]) is int and v["threads"] == 3
if v["mode"] == "offline":
    assert set(v) == {"mode","threads","dict_path"}
    text = Path(v["dict_path"]).read_text()
else:
    assert set(v) == {"mode","threads","endpoint","api_key"}
    assert v["mode"] in ("remote_service","local_service")
    ctx = ssl.create_default_context(cadata=%q)
    client = urllib.request.build_opener(urllib.request.ProxyHandler({}), urllib.request.HTTPSHandler(context=ctx))
    req = urllib.request.Request(v["endpoint"], headers={"Authorization":"Bearer " + v["api_key"]})
    with client.open(req, timeout=5) as response:
        text = response.read().decode()
    if (data / "fail").exists():
        print(v["api_key"], file=sys.stderr)
        print("ARDEA_PROGRESS " + json.dumps(dict(percent=42, message=v["api_key"])), file=sys.stderr)
        sys.exit(23)
Path(r["output_path"]).write_text(json.dumps(dict(protocol_version=1, blocks=[dict(kind="paragraph", raw_text=text)])))
`

func TestConfigurablePluginSettingsE2E(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Python entry requires POSIX shebang support")
	}
	const id = "settings-e2e"
	const keyA, keyB = "fictional-s3-token-a", "fictional-s3-token-b"
	t.Setenv("ARDEA_PLUGINS_CONFIG", filepath.Join(t.TempDir(), "plugins.toml"))
	dir, root := t.TempDir(), t.TempDir()
	t.Setenv("ARDEA_PLUGINS_DIR", filepath.Join(dir, "store"))
	_, err := library.Init(root)
	phaseCheck(t, err)
	f, err := os.OpenFile(filepath.Join(root, "ardea.toml"), os.O_APPEND|os.O_WRONLY, 0)
	phaseCheck(t, err)
	_, err = fmt.Fprintf(f, "\n[parsers.by_ext]\n\".docx\"=%q\n\".txt\"=%q\n", id, id)
	phaseCheck(t, err)
	phaseCheck(t, f.Close())

	server := func(name, key string, calls *atomic.Int32) *httptest.Server {
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			if h := r.Header.Values("Authorization"); len(h) != 1 || h[0] != "Bearer "+key {
				t.Errorf("service %s received an unexpected credential", name)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			fmt.Fprint(w, "Parsed by "+name)
		}))
		t.Cleanup(srv.Close)
		return srv
	}
	var callsA, callsB atomic.Int32
	a, b := server("A", keyA, &callsA), server("B", keyB, &callsB)
	var certs []byte
	for _, srv := range []*httptest.Server{a, b} {
		certs = append(certs, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})...)
	}
	target := runtime.GOOS + "-" + runtime.GOARCH
	entry := "bin/" + target + "/parser"
	pkg := filepath.Join(dir, "settings.ardea-plugin")
	pluginZip(t, pkg, map[string][]byte{
		"plugin.toml": []byte(fmt.Sprintf(configurableManifest, target, entry)),
		entry:         []byte(fmt.Sprintf(configurableParser, certs)),
	})

	ctx := t.Context()
	s, err := Open(root)
	phaseCheck(t, err)
	defer func() {
		if s != nil {
			phaseCheck(t, s.Close())
		}
	}()
	installed, err := s.InstallPluginPackage(ctx, pkg, plugins.InstallOptions{})
	phaseCheck(t, err)
	data := filepath.Join(s.PluginManager().StoreDir, "data", id)
	starts := func() int {
		t.Helper()
		buf, err := os.ReadFile(filepath.Join(data, "starts"))
		if os.IsNotExist(err) {
			return 0
		}
		phaseCheck(t, err)
		return len(buf)
	}
	view, err := s.GetPluginSettings(ctx, id)
	phaseCheck(t, err)
	save := func(values map[string]any, key string) {
		t.Helper()
		in := plugins.SaveSettingsInput{ExpectedConfigRev: view.ConfigRev, Values: values}
		if key != "" {
			in.Secrets = map[string]string{"api_key": key}
		}
		next, err := s.SavePluginSettings(ctx, id, in)
		phaseCheck(t, err)
		if next.ConfigRev <= view.ConfigRev {
			t.Fatal("configuration revision did not advance")
		}
		view = next
	}
	doctor := func() PluginDoctorReport {
		t.Helper()
		reports, err := s.DoctorPlugins(ctx, id, true)
		phaseCheck(t, err)
		if len(reports) != 1 {
			t.Fatalf("got %d reports", len(reports))
		}
		r := reports[0]
		if r.InstanceDigest != installed.Digest || r.ConfigRev != view.ConfigRev || r.ConfigTrustDigest != view.ConfigTrustDigest {
			t.Fatal("doctor reported a different artifact or configuration")
		}
		return r
	}
	refused := func() {
		t.Helper()
		before := starts()
		r := doctor()
		if view.ConfigStatus != "incomplete" || r.ConfigStatus != "incomplete" || r.OK || r.Ran || starts() != before {
			t.Fatal("incomplete configuration did not prevent execution")
		}
		if len(r.Checks) != 1 || r.Checks[0].Name != "configuration" || r.Checks[0].Status != "fail" {
			t.Fatalf("expected configuration refusal: %+v", r.Checks)
		}
	}
	passed := func() PluginDoctorReport {
		t.Helper()
		r := doctor()
		if !r.OK || r.ApplicableRan != 2 || view.ConfigStatus != "ready" {
			t.Fatalf("doctor failed: %+v", r.Checks)
		}
		return r
	}
	refused()
	if starts() != 0 {
		t.Fatal("plugin started before configuration")
	}
	dict := filepath.Join(dir, "dictionary")
	phaseCheck(t, os.WriteFile(dict, []byte("Offline dictionary"), 0600))
	save(map[string]any{"mode": "offline", "threads": 3, "dict_path": dict}, "")
	passed()
	save(map[string]any{"mode": "remote_service", "endpoint": a.URL}, keyA)
	report := passed()
	if callsA.Load() != 2 || callsB.Load() != 0 {
		t.Fatal("unexpected doctor traffic")
	}
	expected := PluginGrantExpectation{ExpectedDigest: report.InstanceDigest, ExpectedConfigRev: report.ConfigRev, ExpectedTrustDigest: report.ConfigTrustDigest}
	phaseCheck(t, s.SetPluginAllowAuto(ctx, id, true))
	phaseCheck(t, s.GrantLibraryPluginAutoScoped(ctx, id, "by_extension", ".docx", expected))

	// Copy a closed library including its parser routes and all local state.
	phaseCheck(t, s.Close())
	s = nil
	copied := t.TempDir()
	phaseCheck(t, os.CopyFS(copied, os.DirFS(root)))
	s, err = Open(root)
	phaseCheck(t, err)
	other := phaseOpen(t, copied)
	doc := filepath.Join(dir, "sample.docx")
	phaseCheck(t, os.WriteFile(doc, parser.DoctorDOCX(), 0600))
	denied := func(lib *Service) {
		t.Helper()
		before := starts()
		_, err := lib.AddBook(ctx, doc, AddOptions{Reparse: true})
		if err == nil || !strings.Contains(err.Error(), "not authorized") || starts() != before {
			t.Fatalf("expected scoped DOCX refusal, got %v", err)
		}
	}
	denied(other)
	result, err := s.AddBook(ctx, doc, AddOptions{})
	phaseCheck(t, err)
	sections, err := s.Meta.ListSections(ctx, result.BookID, result.RevisionID)
	phaseCheck(t, err)
	if len(sections) != 1 || callsA.Load() != 3 {
		t.Fatal("missing automatic DOCX import")
	}
	blocks, err := s.Meta.ListSectionBlocks(ctx, sections[0].SectionID)
	phaseCheck(t, err)
	if len(blocks) != 1 || blocks[0].RawText != "Parsed by A" {
		t.Fatal("missing plugin output in library")
	}
	txt := filepath.Join(dir, "sample.txt")
	phaseCheck(t, os.WriteFile(txt, parser.DoctorTXT(), 0600))
	before := starts()
	fallback, err := s.AddBook(ctx, txt, AddOptions{})
	phaseCheck(t, err)
	if starts() != before || !strings.Contains(strings.Join(fallback.Warnings, " "), "not authorized") {
		t.Fatal("TXT did not fall back after scope refusal")
	}

	revoked := func() {
		t.Helper()
		cfg, err := s.parserConfig.machine()
		phaseCheck(t, err)
		if len(cfg.AutoGrants) != 0 {
			t.Fatal("stale grant retained in registry")
		}
	}
	save(map[string]any{"endpoint": b.URL}, "")
	if view.SecretStatus["api_key"] != "detached" {
		t.Fatal("A credential still attached")
	}
	revoked()
	refused()
	_, err = s.AddBook(ctx, doc, AddOptions{Parser: id, Reparse: true})
	if err == nil || !strings.Contains(err.Error(), "incomplete") || starts() != before || callsB.Load() != 0 {
		t.Fatal("explicit parser bypassed incomplete configuration")
	}
	save(map[string]any{"endpoint": a.URL}, "")
	revoked()
	refused()
	save(nil, keyA)
	passed()
	if view.ConfigTrustDigest != expected.ExpectedTrustDigest {
		t.Fatal("original trust scope was not restored")
	}
	revoked()
	denied(s)
	if err := s.GrantLibraryPluginAutoScoped(ctx, id, "by_extension", ".docx", expected); err == nil {
		t.Fatal("accepted stale doctor result")
	}
	_, err = s.SavePluginSettings(ctx, id, plugins.SaveSettingsInput{ExpectedConfigRev: expected.ExpectedConfigRev, Values: map[string]any{"threads": 4}})
	if err == nil || !strings.Contains(err.Error(), "revision conflict") {
		t.Fatal("expected stale revision conflict")
	}

	current, err := s.GetPluginSettings(ctx, id)
	phaseCheck(t, err)
	if current.ConfigRev != view.ConfigRev || fmt.Sprint(current.Values["threads"]) != "3" {
		t.Fatal("stale save changed the active configuration")
	}

	save(map[string]any{"mode": "local_service", "endpoint": b.URL}, keyB)
	passed()
	if view.EffectiveProcessing != "local_service" || callsB.Load() != 2 {
		t.Fatal("B did not receive authenticated requests")
	}
	phaseCheck(t, os.WriteFile(filepath.Join(data, "fail"), nil, 0600))
	var progress strings.Builder
	_, err = s.AddBook(ctx, doc, AddOptions{Parser: id, Reparse: true, ProgressFn: func(_ int, msg string) { progress.WriteString(msg) }})
	r := doctor()
	output := fmt.Sprint(err, progress.String(), r)
	if strings.Contains(output, keyA) || strings.Contains(output, keyB) {
		t.Fatal("secret leaked through service or doctor")
	}
	if err == nil || !strings.Contains(err.Error(), "exit status 23") || progress.String() != "Parsing document" || r.OK || !r.Ran || strings.Count(strings.Join(r.Errors, " "), "exit status 23") != 2 {
		t.Fatalf("unexpected failure path: %v %v %q", err, r.Checks, progress.String())
	}
}
