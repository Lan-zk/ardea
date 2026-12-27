package configimport_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/Lan-zk/ardea/internal/configimport"
	"github.com/Lan-zk/ardea/internal/library"
)

func TestDiscoverAndApplyMagpie(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			if r.Header.Get("Authorization") != "Bearer sk-gw-secret-1234" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]string{
					{"id": "auto/deepseek-v4-pro"},
					{"id": "auto/deepseek-flash"},
					{"id": "auto/glm-5.3"},
				},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	addr := strings.TrimPrefix(srv.URL, "http://")
	magpieDir := t.TempDir()

	if err := os.WriteFile(filepath.Join(magpieDir, "gateway.json"), []byte(`{"addr":"`+addr+`","version":"0.1.9"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(magpieDir, "caller-keys.json"), []byte(`[{"name":"Magpie","secret":"sk-gw-secret-1234"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(magpieDir, "providers.json"), []byte(`{
		"providers": [
			{
				"id": "zhipu",
				"name": "Zhipu GLM",
				"chat": "https://open.bigmodel.cn/api/coding/paas/v4",
				"key": "sk-zhipu-9999",
				"models": ["glm-5.3-flash", "glm-5.3"]
			},
			{
				"id": "empty",
				"name": "NoKey",
				"chat": "https://example.com/v1",
				"key": ""
			}
		]
	}`), 0o600); err != nil {
		t.Fatal(err)
	}

	snap, err := configimport.DiscoverMagpie(magpieDir)
	if err != nil {
		t.Fatalf("DiscoverMagpie: %v", err)
	}
	if len(snap.Sources) != 2 {
		t.Fatalf("expected 2 sources (gateway + zhipu), got %d", len(snap.Sources))
	}

	gw, err := snap.FindSource("gateway")
	if err != nil {
		t.Fatalf("FindSource gateway: %v", err)
	}
	if !gw.Available || gw.DefaultFast != "auto/deepseek-flash" || gw.DefaultStrong != "auto/deepseek-v4-pro" {
		t.Fatalf("unexpected gateway defaults: %+v", gw)
	}

	t.Setenv("OPENAI_API_KEY", "")
	libDir := filepath.Join(t.TempDir(), "lib")
	if _, err := library.Init(libDir); err != nil {
		t.Fatal(err)
	}
	lib, err := library.Open(libDir)
	if err != nil {
		t.Fatal(err)
	}

	configimport.ApplyMagpieSource(&lib.Config, gw, "", "")
	if err := configimport.SaveConfigAtomic(lib.Root, lib.Config); err != nil {
		t.Fatal(err)
	}

	rawToml, err := os.ReadFile(filepath.Join(libDir, "ardea.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawToml), "sk-gw-secret-1234") {
		t.Fatalf("ardea.toml leaked API key:\n%s", rawToml)
	}
	credPath := filepath.Join(libDir, ".ardea.credentials.toml")
	credInfo, err := os.Stat(credPath)
	if err != nil {
		t.Fatalf("missing credentials file: %v", err)
	}
	if runtime.GOOS != "windows" && credInfo.Mode().Perm() != 0o600 {
		t.Fatalf("credentials file mode = %o, want 0600", credInfo.Mode().Perm())
	}
	rawCreds, err := os.ReadFile(credPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rawCreds), "sk-gw-secret-1234") {
		t.Fatalf("credentials file missing API key:\n%s", rawCreds)
	}

	reopened, err := library.Open(libDir)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.Config.LLM.BaseURL != srv.URL+"/v1" || reopened.Config.LLM.APIKey != "sk-gw-secret-1234" {
		t.Fatalf("unexpected saved LLM config: %+v", reopened.Config.LLM)
	}
	if strings.Contains(string(rawToml), "[embedding]") || strings.Contains(string(rawCreds), "embedding") {
		t.Fatalf("legacy embedding sections must not be written:\n%s\n%s", rawToml, rawCreds)
	}
}

func TestSaveConfigAtomicPreservesParserSettings(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "ardea.toml")
	const input = `
[parsers]
ocr_parser = "scan"
ocr_fallback = "prompt"
[parsers.by_ext]
".pdf" = "pdfium"
[parsers.by_profile]
scanned = "scan"
[plugins.legacy]
command = "legacy"
args = ["--stdio"]
extensions = [".pdf"]
timeout_sec = 42
`
	if err := os.WriteFile(path, []byte(input), 0644); err != nil {
		t.Fatal(err)
	}
	cfg, err := library.LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Parsers.ByExt[".pdf"] != "pdfium" || cfg.Parsers.ByProfile["scanned"] != "scan" || cfg.Parsers.OCRParser != "scan" || cfg.Parsers.OCRFallback != "prompt" || cfg.Plugins["legacy"].Command != "legacy" {
		t.Fatalf("incomplete config: %+v %+v", cfg.Parsers, cfg.Plugins)
	}
	configimport.ApplyMagpieSource(&cfg, configimport.MagpieSource{}, "fast", "strong")
	if err := configimport.SaveConfigAtomic(root, cfg); err != nil {
		t.Fatal(err)
	}
	got, err := library.LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Parsers, cfg.Parsers) || !reflect.DeepEqual(got.Plugins, cfg.Plugins) {
		t.Fatalf("parser settings changed: %+v %+v", got.Parsers, got.Plugins)
	}
}
