package api_test

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Lan-zk/ardea/internal/api"
	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/plugins"
	"github.com/Lan-zk/ardea/internal/service"
)

func TestPluginSettingsBoundary(t *testing.T) {
	t.Setenv("ARDEA_PLUGINS_CONFIG", filepath.Join(t.TempDir(), "plugins.toml"))
	t.Setenv("ARDEA_PLUGINS_DIR", "")
	if runtime.GOOS == "windows" {
		t.Skip("fixture requires a shebang")
	}
	ctx := t.Context()
	svc := openService(t)
	pkg := t.TempDir()
	manifest := fmt.Sprintf(`manifest_version=2
protocol_version=1
id="sample"
name="Sample"
role="parser"
version="1"
processing="remote_service"
extensions=[".txt"]
[targets.%s-%s]
entry="parse"
[[settings]]
key="url"
type="url"
label="Endpoint"
default="https://private.example/one"
[[settings]]
key="token"
type="secret"
label="Token"
`, runtime.GOOS, runtime.GOARCH)
	check(t, os.WriteFile(filepath.Join(pkg, "plugin.toml"), []byte(manifest), 0600))
	check(t, os.WriteFile(filepath.Join(pkg, "parse"), []byte(`#!/usr/bin/env python3
import os,json
values=json.load(open(os.environ["ARDEA_PLUGIN_SETTINGS_FILE"]))["values"]
with open(os.path.join(os.environ["ARDEA_PLUGIN_DATA_DIR"],"runs"),"a") as f:
    f.write("present\n" if "token" in values else "absent\n")
json.dump(dict(protocol_version=1,warnings=[values.get("token","none")],blocks=[dict(kind="paragraph",raw_text="Sample book.")]),open("result.json","w"))
`), 0700))
	_, err := svc.InstallPluginPackage(ctx, pkg, plugins.InstallOptions{})
	check(t, err)
	view, err := svc.GetPluginSettings(ctx, "sample")
	check(t, err)
	const token = "synthetic-secret-marker"
	view, err = svc.SavePluginSettings(ctx, "sample", plugins.SaveSettingsInput{ExpectedConfigRev: view.ConfigRev, Secrets: map[string]string{"token": token}})
	check(t, err)
	check(t, svc.SetPluginAllowAuto(ctx, "sample", true))
	check(t, svc.GrantLibraryPluginAutoScoped(ctx, "sample", "by_extension", ".txt", service.PluginGrantExpectation{ExpectedDigest: view.Digest, ExpectedConfigRev: view.ConfigRev, ExpectedTrustDigest: view.ConfigTrustDigest}))
	svc.Lib.Config.Parsers.ByExt = map[string]string{".txt": "sample"}
	path := filepath.Join(t.TempDir(), "sample.txt")
	check(t, os.WriteFile(path, []byte("sample"), 0600))
	body, err := json.Marshal(map[string]string{"path": path})
	check(t, err)
	h := api.NewServer(svc).Handler()
	for _, r := range []struct{ method, path, want string }{{"GET", "plugins", `"config_status":"ready"`}, {"POST", "plugins/sample/doctor", `"has_settings":true`}, {"POST", "books", "[REDACTED]"}} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(r.method, "/api/v1/"+r.path, strings.NewReader(string(body))))
		response := w.Body.String()
		if w.Code != 200 || strings.Contains(response, token) || strings.Contains(response, "private.example") || !strings.Contains(response, r.want) {
			t.Fatalf("%s returned %d, expected sanitized %s", r.path, w.Code, r.want)
		}
	}
	view, err = svc.SavePluginSettings(ctx, "sample", plugins.SaveSettingsInput{ExpectedConfigRev: view.ConfigRev, Values: map[string]any{"url": "https://private.example/two"}})
	check(t, err)
	if view.SecretStatus["token"] != "detached" {
		t.Fatal("credential still attached")
	}
	reports, err := svc.DoctorPlugins(ctx, "sample", true)
	check(t, err)
	if !reports[0].OK || !reports[0].Ran || reports[0].ConfigRev != view.ConfigRev || reports[0].LibraryGranted {
		t.Fatal("invalid diagnostic state")
	}
	_, err = svc.AddBook(ctx, path, service.AddOptions{Parser: "sample", Reparse: true})
	check(t, err)
	store := svc.PluginManager().StoreDir
	marker, err := os.ReadFile(filepath.Join(store, "data", "sample", "runs"))
	check(t, err)
	if string(marker) != "present\nabsent\nabsent\n" {
		t.Fatalf("unexpected credential usage: %q", marker)
	}
	check(t, svc.RegisterManualPlugin(ctx, "other", library.MachineParserEntry{Command: "python3", Extensions: []string{".txt"}}))
	check(t, os.WriteFile(filepath.Join(store, "config", "sample", fmt.Sprintf("%d.json", view.ConfigRev)), []byte("{"), 0600))
	other := openService(t)
	reports, err = other.DoctorPlugins(ctx, "", false)
	check(t, err)
	if len(reports) != 2 || !reports[0].OK || reports[1].OK || reports[1].ConfigStatus != "invalid" {
		t.Fatal("corruption did not stay local")
	}
}
