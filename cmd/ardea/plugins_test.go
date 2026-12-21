package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/plugins"
)

func TestPluginEditsRevokeGrants(t *testing.T) {
	t.Setenv("ARDEA_PLUGINS_CONFIG", filepath.Join(t.TempDir(), "plugins.toml"))
	path := os.Getenv("ARDEA_PLUGINS_CONFIG")
	root := t.TempDir()
	edit := func(args ...string) {
		t.Helper()
		cmd := newPluginsCmd(&cliOptions{})
		cmd.SetArgs(args)
		if err := cmd.Execute(); err != nil {
			t.Fatal(err)
		}
	}
	edit("register", "sample", "--command", "first", "--allow-auto")
	for _, action := range [][]string{{"register", "sample", "--command", "second", "--allow-auto"}, {"remove", "sample"}} {
		if err := library.UpdateMachinePlugins(t.Context(), path, func(cfg *library.MachinePluginsConfig) error {
			return library.GrantAuto(cfg, root, "sample", "book_hint")
		}); err != nil {
			t.Fatal(err)
		}
		edit(action...)
		cfg, err := library.LoadMachinePlugins(path)
		if err != nil {
			t.Fatal(err)
		}
		if len(cfg.AutoGrants) != 0 {
			t.Fatalf("%v retained grants: %+v", action, cfg.AutoGrants)
		}
	}
}

func TestManagedPluginCommands(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses /bin/sh")
	}
	t.Setenv("ARDEA_PLUGINS_CONFIG", filepath.Join(t.TempDir(), "plugins.toml"))
	t.Setenv("ARDEA_PLUGINS_DIR", "")
	root, pkg := t.TempDir(), t.TempDir()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	_, err := library.Init(root)
	check(err)
	execute := func(args ...string) error {
		cmd := newRootCmd()
		cmd.SilenceUsage = true
		cmd.SetArgs(append([]string{"--json", "-L", root}, args...))
		return cmd.Execute()
	}
	manifest := fmt.Sprintf(`manifest_version=1
protocol_version=1
id="sample"
name="Sample"
version="1"
role="parser"
extensions=[".custom"]
[targets.%s-%s]
entry="parse"
`, runtime.GOOS, runtime.GOARCH)
	check(os.WriteFile(filepath.Join(pkg, "plugin.toml"), []byte(manifest), 0600))
	script := `#!/bin/sh
echo '{"protocol_version":1,"blocks":[{"kind":"paragraph","raw_text":"Managed parser output."}]}' > result.json
`
	check(os.WriteFile(filepath.Join(pkg, "parse"), []byte(script), 0600))
	book := filepath.Join(t.TempDir(), "book.custom")
	check(os.WriteFile(book, []byte("book"), 0600))
	check(execute("plugins", "install", pkg))
	check(execute("add", book, "--parser", "sample"))
	check(execute("plugins", "disable", "sample"))
	if execute("add", book, "--parser", "sample", "--reparse") == nil {
		t.Fatal("disabled plugin accepted")
	}
	check(execute("plugins", "install", pkg, "--replace"))
	check(execute("plugins", "enable", "sample"))
	check(execute("add", book, "--parser", "sample", "--reparse"))
	check(execute("plugins", "uninstall", "sample", "--purge-data"))
	store, err := library.DefaultPluginsStoreDir()
	check(err)
	if _, err := os.Stat(filepath.Join(store, "data", "sample")); !os.IsNotExist(err) {
		t.Fatal("plugin data not purged", err)
	}
}

func runDoctorCLI(t *testing.T, root string, jsonOutput bool, args ...string) int {
	t.Helper()
	full := []string{"-L", root}
	if jsonOutput {
		full = append([]string{"--json"}, full...)
	}
	full = append(full, "plugins", "doctor")
	full = append(full, args...)
	cmd := newRootCmd()
	cmd.SetArgs(full)
	return exitCodeOf(cmd.Execute())
}

func TestDoctorCommandExitCodes(t *testing.T) {
	t.Setenv("ARDEA_PLUGINS_CONFIG", filepath.Join(t.TempDir(), "plugins.toml"))
	root := t.TempDir()
	if _, err := library.Init(root); err != nil {
		t.Fatal(err)
	}
	pass := `import sys, json
request = json.load(open(sys.argv[-1]))
json.dump({"protocol_version": 1, "blocks": [{"kind": "paragraph", "raw_text": "Ardea Doctor TXT Sample"}]}, open(request["output_path"], "w"))
`
	fail := `raise SystemExit(7)`
	cfg := library.MachinePluginsConfig{Parsers: map[string]library.MachineParserEntry{
		"pass":     {Command: "python3", Extensions: []string{".txt"}, Capabilities: []string{"text"}, Args: []string{"-c", pass}},
		"fail":     {Command: "python3", Extensions: []string{".txt"}, Capabilities: []string{"text"}, Args: []string{"-c", fail}},
		"nosample": {Command: "python3", Extensions: []string{".custom"}, Args: []string{"-c", fail}},
	}}
	if err := library.SaveMachinePlugins(os.Getenv("ARDEA_PLUGINS_CONFIG"), cfg); err != nil {
		t.Fatal(err)
	}
	for _, jsonOutput := range []bool{false, true} {
		name := "plain"
		if jsonOutput {
			name = "json"
		}
		t.Run(name, func(t *testing.T) {
			for _, tc := range []struct {
				name string
				args []string
				want int
			}{
				{"pass", []string{"pass", "--run"}, 0},
				{"fail", []string{"fail", "--run"}, 1},
				{"no applicable sample", []string{"nosample", "--run"}, 2},
				{"unregistered", []string{"missing", "--run"}, 2},
				{"arg error", []string{"pass", "extra", "--run"}, 2},
			} {
				if got := runDoctorCLI(t, root, jsonOutput, tc.args...); got != tc.want {
					t.Fatalf("%s: exit code = %d, want %d", tc.name, got, tc.want)
				}
			}
		})
	}
}

func TestDoctorCommandCanceledExitCode(t *testing.T) {
	t.Setenv("ARDEA_PLUGINS_CONFIG", filepath.Join(t.TempDir(), "plugins.toml"))
	root := t.TempDir()
	if _, err := library.Init(root); err != nil {
		t.Fatal(err)
	}
	entry := library.MachineParserEntry{
		Command: "python3", Extensions: []string{".txt"}, Capabilities: []string{"text"},
		Args: []string{"-c", `import sys, json
request = json.load(open(sys.argv[-1]))
json.dump({"protocol_version": 1, "blocks": [{"kind": "paragraph", "raw_text": "Ardea Doctor TXT Sample"}]}, open(request["output_path"], "w"))
`},
	}
	if err := library.SaveMachinePlugins(os.Getenv("ARDEA_PLUGINS_CONFIG"), library.MachinePluginsConfig{Parsers: map[string]library.MachineParserEntry{"pass": entry}}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	cmd := newRootCmd()
	cmd.SetContext(ctx)
	cmd.SetArgs([]string{"-L", root, "plugins", "doctor", "pass", "--run"})
	if code := exitCodeOf(cmd.Execute()); code != 130 {
		t.Fatalf("canceled doctor exit code = %d, want 130", code)
	}
}

func TestPluginConfigWithoutLibrary(t *testing.T) {
	t.Setenv("ARDEA_PLUGINS_CONFIG", filepath.Join(t.TempDir(), "plugins.toml"))
	t.Setenv("ARDEA_PLUGINS_DIR", "")
	pkg := t.TempDir()
	manifest := fmt.Sprintf(`manifest_version=2
protocol_version=1
id="sample"
name="Sample"
version="1"
role="parser"
processing="remote_service"
extensions=[".custom"]
[targets.%s-%s]
entry="parse"
[[settings]]
key="endpoint"
label="Endpoint"
type="url"
required=true
[[settings]]
key="token"
label="Token"
type="secret"
required=true
[[settings]]
key="toggle"
label="Toggle"
type="bool"
[[settings]]
key="count"
label="Count"
type="int"
`, runtime.GOOS, runtime.GOARCH)
	for name, content := range map[string]string{"plugin.toml": manifest, "parse": "fixture"} {
		if err := os.WriteFile(filepath.Join(pkg, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	mgr, err := plugins.NewDefaultManager()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = mgr.Install(t.Context(), pkg, plugins.InstallOptions{}); err != nil {
		t.Fatal(err)
	}
	const token = "fixture-only-secret"
	run := func(ok bool, args ...string) string {
		t.Helper()
		cmd := newRootCmd()
		cmd.SetArgs(append([]string{"-L", t.TempDir(), "plugins", "config", "sample"}, args...))
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cmd.SetIn(strings.NewReader(token + "\n"))
		err := cmd.Execute()
		if strings.Contains(buf.String()+fmt.Sprint(err), token) {
			t.Fatal("credential in output")
		}
		if ok != (err == nil) {
			t.Fatalf("expected success=%v, got %v", ok, err)
		}
		return buf.String()
	}
	run(false, "set", "token", token)
	run(false, "set", "token", token, "--secret-stdin")
	run(false, "set", "toggle", "--secret-stdin")
	run(true, "set", "toggle", "false")
	run(true, "set", "count", "0")
	run(true, "set", "endpoint", "https://EXAMPLE.org:443/v1")
	run(true, "set", "token", "--secret-stdin")
	got := run(true, "--json")
	if !json.Valid([]byte(got)) || !strings.Contains(got, `"config_status":"ready"`) || !strings.Contains(got, `"active_endpoints":["https://example.org/v1"]`) {
		t.Fatal(got)
	}
	if got = run(true, "unset", "token"); !strings.Contains(got, "config=incomplete") || !strings.Contains(got, "status=unset") {
		t.Fatal(got)
	}
}
