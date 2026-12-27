package library

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
)

func TestDefaultPluginsConfigPath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	for _, override := range []string{"", filepath.Join(home, "custom.toml")} {
		t.Setenv("ARDEA_PLUGINS_CONFIG", override)
		want := override
		if want == "" {
			want = filepath.Join(home, ".config", "ardea", "plugins.toml")
		}
		if got, err := DefaultPluginsConfigPath(); err != nil || got != want {
			t.Fatalf("got %q, %v, want %q", got, err, want)
		}
	}
}

func TestValidateParserID(t *testing.T) {
	for _, id := range []string{"auto", "markdown", "txt", "epub", "pdfium", "", "_x", "-x", "A", "a.b", "x/y", "a ", "中文"} {
		if ValidateParserID(id) == nil {
			t.Errorf("accepted %q", id)
		}
	}
	for _, id := range []string{"a", "0", "3d_ocr-v2"} {
		if err := ValidateParserID(id); err != nil {
			t.Error(err)
		}
	}
}

func TestLoadMachinePlugins(t *testing.T) {
	path := filepath.Join(t.TempDir(), "plugins.toml")
	for i, data := range []string{"", "", "# empty\n", "[parsers]"} {
		// First read a missing file, then an empty one.
		if i > 0 {
			if err := os.WriteFile(path, []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
		}
		cfg, err := LoadMachinePlugins(path)
		if err != nil || cfg.Parsers == nil || len(cfg.Parsers) != 0 {
			t.Fatalf("empty registry: %+v, %v", cfg, err)
		}
	}
	for _, data := range []string{"[broken", "[parsers.auto]\ncommand='x'", "[parsers.Bad]\ncommand='x'", "[parsers.x]", "[parsers.x]\ncommand=' '", "[parsers.x]\ncommand='x'\nallow_autoo=true"} {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if cfg, err := LoadMachinePlugins(path); err == nil || len(cfg.Parsers) != 0 {
			t.Errorf("invalid registry %q: %+v, %v", data, cfg, err)
		}
	}
}

func TestMachinePluginsAtomicRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ardea", "plugins.toml")
	cfg := MachinePluginsConfig{Parsers: map[string]MachineParserEntry{
		"ocr-v2": {Command: "ocr", Args: []string{"--stdio"}, Extensions: []string{".pdf"}, Capabilities: []string{"ocr"}, AllowAuto: true, TimeoutSec: 300, EnvPass: []string{"LANG"}},
	}}
	if err := SaveMachinePlugins(path, MachinePluginsConfig{}); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	// Force Windows lazy loadFileId before atomic replacement removes the original path.
	_ = os.SameFile(before, before)
	if err := SaveMachinePlugins(path, cfg); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if os.SameFile(before, after) || (runtime.GOOS != "windows" && after.Mode().Perm() != 0600) {
		t.Fatalf("expected atomic replacement with private permissions: %v", after)
	}
	for _, invalid := range []map[string]MachineParserEntry{{"txt": {Command: "x"}}, {"ocr": {Command: " "}}} {
		if err := SaveMachinePlugins(path, MachinePluginsConfig{Parsers: invalid}); err == nil {
			t.Fatal("saved invalid registry")
		}
	}
	if got, err := LoadMachinePlugins(path); err != nil || !reflect.DeepEqual(got, cfg) {
		t.Fatalf("got %+v, %v, want %+v", got, err, cfg)
	}
}

func TestPluginSourceValidation(t *testing.T) {
	t.Setenv("ARDEA_PLUGINS_CONFIG", filepath.Join(t.TempDir(), "plugins.toml"))
	managed := MachineParserEntry{Source: "managed", Instance: "v1", Digest: "abc", Entry: "bin/ocr"}
	cfg := MachinePluginsConfig{Parsers: map[string]MachineParserEntry{"ocr": managed}}
	if err := cfg.validate(); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*MachineParserEntry){
		func(e *MachineParserEntry) { e.Command = "x" },
		func(e *MachineParserEntry) { e.Args = []string{"x"} },
		func(e *MachineParserEntry) { e.EnvPass = []string{"LANG"} },
		func(e *MachineParserEntry) { e.Instance = "" },
		func(e *MachineParserEntry) { e.Digest = "" },
		func(e *MachineParserEntry) { e.Processing = "network" },
		func(e *MachineParserEntry) { e.Source = "custom" },
	} {
		e := managed
		change(&e)
		cfg.Parsers["ocr"] = e
		if cfg.validate() == nil {
			t.Errorf("accepted %+v", e)
		}
	}
	for _, path := range []string{"", ".", "../escape", "a/../b", "/abs", "C:/cmd", "..\\cmd"} {
		e := managed
		e.Entry = path
		cfg.Parsers["ocr"] = e
		if cfg.validate() == nil {
			t.Errorf("accepted entry %q", path)
		}
	}
	for _, e := range []MachineParserEntry{{Source: "manual", Command: "x", Entry: "x"}, {Command: "x", Instance: "v1"}} {
		cfg.Parsers["ocr"] = e
		if cfg.validate() == nil {
			t.Errorf("accepted %+v", e)
		}
	}
}

func TestAutoGrantIdentity(t *testing.T) {
	t.Setenv("ARDEA_PLUGINS_CONFIG", filepath.Join(t.TempDir(), "plugins.toml"))
	base := t.TempDir()
	dir := filepath.Join(base, "lib")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	canonical, id, err := DirectoryIdentity(dir)
	if err != nil || !filepath.IsAbs(canonical) || id == "" {
		t.Fatalf("%s %s %v", canonical, id, err)
	}
	entry := MachineParserEntry{Command: "ocr", AllowAuto: true}
	cfg := MachinePluginsConfig{Parsers: map[string]MachineParserEntry{"ocr": entry}}
	if GrantAuto(&cfg, dir, "ocr", "invalid") == nil {
		t.Fatal("accepted bad purpose")
	}
	for range 2 {
		if err := GrantAuto(&cfg, dir, "ocr", "book_hint"); err != nil {
			t.Fatal(err)
		}
	}
	valid := func(path string) bool { return HasValidAutoGrant(cfg, path, "ocr", "book_hint") }
	if len(cfg.AutoGrants) != 1 || !valid(canonical) || HasValidAutoGrant(cfg, dir, "ocr", "by_profile") {
		t.Fatal(cfg.AutoGrants)
	}
	if runtime.GOOS != "windows" {
		link := filepath.Join(base, "alias")
		if err := os.Symlink(dir, link); err != nil || !valid(link) {
			t.Fatalf("alias: %v", err)
		}
	}
	disabled := false
	for _, changed := range []MachineParserEntry{
		{Command: "ocr", AllowAuto: true, Enabled: &disabled},
		{Command: "ocr", AllowAuto: true, Processing: "remote_service"},
		{Command: "ocr"},
		{Command: "ocr", AllowAuto: true, Args: []string{"--new"}},
	} {
		cfg.Parsers["ocr"] = changed
		if valid(dir) {
			t.Errorf("grant still valid for %+v", changed)
		}
	}
	cfg.Parsers["ocr"] = entry
	moved := filepath.Join(base, "moved")
	if err := os.Rename(dir, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(dir, os.DirFS(moved)); err != nil {
		t.Fatal(err)
	}
	if valid(moved) || valid(dir) {
		t.Fatal("grant valid after move or copy to original path")
	}
	RevokeAutoGrantsForStaleDigest(&cfg, "ocr", EffectiveDigest(entry))
	if len(cfg.AutoGrants) != 1 {
		t.Fatal("revoked current digest")
	}
	RevokeAutoGrantsForStaleDigest(&cfg, "ocr", "changed")
	if len(cfg.AutoGrants) != 0 {
		t.Fatal("kept stale digest")
	}
}

func TestUpdateMachinePlugins(t *testing.T) {
	if id := os.Getenv("ARDEA_TEST_PLUGIN_WRITER"); id != "" {
		if err := UpdateMachinePlugins(t.Context(), os.Getenv("ARDEA_PLUGINS_CONFIG"), func(cfg *MachinePluginsConfig) error {
			cfg.Parsers[id] = MachineParserEntry{Command: id}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		return
	}
	path := filepath.Join(t.TempDir(), "plugins.toml")
	t.Setenv("ARDEA_PLUGINS_CONFIG", path)
	t.Setenv("ARDEA_PLUGINS_DIR", "")
	if dir, err := DefaultPluginsStoreDir(); err != nil || dir != filepath.Join(filepath.Dir(path), "plugins-store") {
		t.Fatal(dir, err)
	}
	lock, err := DefaultPluginsLockPath()
	if err != nil || lock != filepath.Join(filepath.Dir(path), "plugins.lock") {
		t.Fatal(lock, err)
	}
	release, err := AcquireLockPath(t.Context(), lock)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err = UpdateMachinePlugins(ctx, path, func(*MachinePluginsConfig) error { t.Fatal("mutated while locked"); return nil })
	release()
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	const count = 4
	results := make(chan error, count)
	for i := range count {
		go func() {
			cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestUpdateMachinePlugins$")
			cmd.Env = append(os.Environ(), fmt.Sprintf("ARDEA_TEST_PLUGIN_WRITER=ocr%d", i))
			out, err := cmd.CombinedOutput()
			if err != nil {
				err = fmt.Errorf("%w: %s", err, out)
			}
			results <- err
		}()
	}
	for range count {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	sentinel := errors.New("abort")
	err = UpdateMachinePlugins(t.Context(), path, func(cfg *MachinePluginsConfig) error { clear(cfg.Parsers); return sentinel })
	if !errors.Is(err, sentinel) {
		t.Fatal(err)
	}
	cfg, err := LoadMachinePlugins(path)
	if err != nil || len(cfg.Parsers) != count {
		t.Fatal(cfg, err)
	}
}

func TestManagedGrantRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "plugins.toml")
	t.Setenv("ARDEA_PLUGINS_CONFIG", path)
	dir := t.TempDir()
	enabled := false
	entry := MachineParserEntry{Source: "managed", Instance: "v1", Digest: "abc", Entry: "bin/ocr", AllowAuto: true, Enabled: &enabled}
	err := UpdateMachinePlugins(t.Context(), path, func(cfg *MachinePluginsConfig) error {
		cfg.SchemaVersion = 1
		cfg.Parsers["ocr"] = entry
		return GrantAuto(cfg, dir, "ocr", "by_extension")
	})
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadMachinePlugins(path)
	if err != nil || cfg.SchemaVersion != 1 || cfg.Parsers["ocr"].IsEnabled() || len(cfg.AutoGrants) != 1 {
		t.Fatal(cfg, err)
	}
	enabled = true
	cfg.Parsers["ocr"] = entry
	if !HasValidAutoGrant(cfg, dir, "ocr", "by_extension") {
		t.Fatal("grant lost after round trip")
	}
	entry.Digest = "def"
	cfg.Parsers["ocr"] = entry
	if HasValidAutoGrant(cfg, dir, "ocr", "by_extension") {
		t.Fatal("grant valid after upgrade")
	}
	cfg.AutoGrants[0].LibraryIdentity = ""
	if cfg.validate() == nil {
		t.Fatal("accepted empty directory identity")
	}
	RevokeAutoGrantsForPlugin(&cfg, "ocr")
	if len(cfg.AutoGrants) != 0 {
		t.Fatal("grant not revoked")
	}
}

func TestScopedRemoteGrantAndRegistryBinding(t *testing.T) {
	path := filepath.Join(t.TempDir(), "plugins.toml")
	t.Setenv("ARDEA_PLUGINS_CONFIG", path)
	store := t.TempDir()
	t.Setenv("ARDEA_PLUGINS_DIR", store)
	dir := t.TempDir()
	entry := MachineParserEntry{Source: "managed", Instance: "inst_x", Entry: "parser", Digest: "artifact", AllowAuto: true, EffectiveProcessing: "remote_service", ActiveEndpoints: []string{"https://example.org"}, ConfigStatus: "ready", ConfigTrustDigest: "trust"}
	cfg := MachinePluginsConfig{SchemaVersion: 1, Parsers: map[string]MachineParserEntry{"example": entry}}
	const old = "schema_version=1\n"
	if err := os.WriteFile(path, []byte(old), 0600); err != nil {
		t.Fatal(err)
	}
	if err := GrantAutoScoped(&cfg, dir, "example", "by_extension", ".docx"); err != nil {
		t.Fatal(err)
	}
	if err := SaveMachinePlugins(path, cfg); err != nil {
		t.Fatal(err)
	}
	if err := SaveMachinePlugins(path, cfg); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(path + ".v1.bak"); err != nil || string(data) != old {
		t.Fatal("invalid v1 backup", err)
	}
	cfg, err := LoadMachinePlugins(path)
	if err != nil {
		t.Fatal(err)
	}
	valid := func(ext string) bool { return HasValidAutoGrantScoped(cfg, dir, "example", "by_extension", ext) }
	if cfg.SchemaVersion != 2 || !valid(".docx") || valid(".pdf") {
		t.Fatal("invalid scope")
	}
	for _, mutate := range []func(*MachineParserEntry){
		func(e *MachineParserEntry) { e.ActiveEndpoints = nil },
		func(e *MachineParserEntry) { e.ConfigTrustDigest = "" },
		func(e *MachineParserEntry) { e.ConfigTrustDigest = "new" },
		func(e *MachineParserEntry) { e.ConfigStatus = "invalid" },
		func(e *MachineParserEntry) { e.ConfigStatus = "incomplete" },
	} {
		e := entry
		mutate(&e)
		cfg.Parsers["example"] = e
		if valid(".docx") {
			t.Fatal("accepted stale remote grant")
		}
	}
	cfg.Parsers["example"] = entry
	cfg.AutoGrants[0].ConfigTrustDigest = ""
	if valid(".docx") {
		t.Fatal("legacy remote grant")
	}
	other := filepath.Join(t.TempDir(), "plugins.toml")
	t.Setenv("ARDEA_PLUGINS_CONFIG", other)
	if err := SaveMachinePlugins(other, cfg); err == nil {
		t.Fatal("second registry claimed store")
	}
	if _, err := os.Stat(other); !os.IsNotExist(err) {
		t.Fatal("wrote conflicting registry")
	}
}
