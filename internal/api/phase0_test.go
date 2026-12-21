package api_test

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Lan-zk/ardea/internal/api"
	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/service"
)

func TestConfigIsolatesMachinePlugins(t *testing.T) {
	t.Setenv("ARDEA_PLUGINS_CONFIG", filepath.Join(t.TempDir(), "plugins.toml"))
	path := os.Getenv("ARDEA_PLUGINS_CONFIG")
	check(t, os.WriteFile(path, []byte("[parsers.local]\ncommand='machine-only'\n"), 0600))
	svc := openService(t, service.WithPluginsConfig(path))
	cfgPath := filepath.Join(svc.Lib.Root, "ardea.toml")
	f, err := os.OpenFile(cfgPath, os.O_APPEND|os.O_WRONLY, 0600)
	check(t, err)
	_, err = f.WriteString("\n[parsers.by_ext]\n'.pdf'='local'\n[plugins.legacy]\ncommand='legacy-only'\nargs=['--keep']\n")
	check(t, err)
	check(t, f.Close())
	check(t, svc.ReloadConfig())
	// A library update must succeed even if reading the machine registry would fail.
	check(t, os.WriteFile(path, []byte("invalid["), 0600))
	h := api.NewServer(svc).Handler()
	for _, method := range []string{"GET", "PUT"} {
		body := ""
		if method == "PUT" {
			body = `{"library":{"name":"Changed"},"plugins":{"legacy":{"command":"overwrite"}}}`
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, "/api/v1/config", strings.NewReader(body)))
		if w.Code != 200 || strings.Contains(w.Body.String(), "machine-only") || strings.Contains(w.Body.String(), "legacy-only") {
			t.Fatalf("%s: %d %s", method, w.Code, w.Body.String())
		}
	}
	data, err := os.ReadFile(path)
	check(t, err)
	if string(data) != "invalid[" {
		t.Fatal("machine config overwritten")
	}
	cfg, err := library.LoadConfig(cfgPath)
	check(t, err)
	if cfg.Parsers.ByExt[".pdf"] != "local" || cfg.Plugins["legacy"].Command != "legacy-only" || strings.Join(cfg.Plugins["legacy"].Args, "") != "--keep" {
		t.Fatal("lost library parser settings")
	}
}

func TestPluginHTTPBoundary(t *testing.T) {
	t.Setenv("ARDEA_PLUGINS_CONFIG", filepath.Join(t.TempDir(), "plugins.toml"))
	check(t, library.SaveMachinePlugins(os.Getenv("ARDEA_PLUGINS_CONFIG"), library.MachinePluginsConfig{
		Parsers: map[string]library.MachineParserEntry{
			"local":   {Name: "Local", Command: "private-absent-command", Args: []string{"private-arg"}, EnvPass: []string{"private-env"}, Extensions: []string{".md"}, AllowAuto: true},
			"managed": {Source: "managed", Instance: "private-instance", Entry: "private-entry", Digest: "private-digest"},
		},
	}))
	svc := openService(t)
	h := api.NewServer(svc).Handler()
	request := func(method, path, body string, want int) string {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, "/api/v1/"+path, strings.NewReader(body)))
		if w.Code != want {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	for _, route := range []struct{ method, path string }{{"GET", "plugins"}, {"POST", "plugins/local/doctor"}} {
		body := request(route.method, route.path, "", 200)
		var items []map[string]any
		check(t, json.Unmarshal([]byte(body), &items))
		if len(items) == 0 || items[0]["name"] != "Local" || items[0]["enabled"] != true || strings.Contains(body, "private-") {
			t.Fatalf("unexpected plugin data: %s", body)
		}
		for _, item := range items {
			for _, key := range []string{"command", "args", "env_pass", "entry", "data_dir", "instance", "executable"} {
				if _, ok := item[key]; ok {
					t.Fatalf("exposed %s: %s", key, body)
				}
			}
		}
	}
	request("POST", "plugins/local/doctor?run=true", "", 403)
	path := filepath.Join(t.TempDir(), "sample.md")
	check(t, os.WriteFile(path, []byte("# Title\n\nSome text."), 0600))
	data, err := json.Marshal(map[string]any{"path": path, "parser": "local"})
	check(t, err)
	body := request("POST", "books", string(data), 200)
	if !strings.Contains(body, "book_hint") {
		t.Fatalf("missing fallback warning: %s", body)
	}
	request("POST", "books", `{"path":"sample.md","parser":"local","FromAPI":false}`, 400)
}

func TestPluginPrivatePaths(t *testing.T) {
	t.Setenv("ARDEA_PLUGINS_CONFIG", filepath.Join(t.TempDir(), "plugins.toml"))
	t.Setenv("ARDEA_PLUGINS_DIR", t.TempDir())
	svc := openService(t)
	h := api.NewServer(svc).Handler()
	m := svc.PluginManager()
	paths := []string{filepath.Dir(m.ConfigPath), m.StoreDir}
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(m.StoreDir, alias); err == nil {
		paths = append(paths, alias)
	}
	for _, dir := range paths {
		for route, field := range map[string]string{"books": "path", "export/html": "out_dir", "config/import-magpie": "dir"} {
			target := filepath.Join(dir, "missing", "child")
			body, err := json.Marshal(map[string]string{field: target})
			check(t, err)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest("POST", "/api/v1/"+route, strings.NewReader(string(body))))
			if w.Code != 400 || strings.Contains(w.Body.String(), dir) {
				t.Fatalf("unexpected response for %s: %d %s", route, w.Code, w.Body.String())
			}
			if _, err := os.Stat(target); !os.IsNotExist(err) {
				t.Fatalf("unexpected file %s: %v", target, err)
			}
		}
	}
}
