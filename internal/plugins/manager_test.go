package plugins

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/Lan-zk/ardea/internal/library"
)

func managerFixture(t *testing.T) (*Manager, string) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("ARDEA_PLUGINS_CONFIG", filepath.Join(root, "plugins.toml"))
	t.Setenv("ARDEA_PLUGINS_DIR", "")
	m, err := NewDefaultManager()
	checkManager(t, err)
	pkg := filepath.Join(root, "source")
	checkManager(t, os.Mkdir(pkg, 0755))
	manifest := fmt.Sprintf(`manifest_version=1
protocol_version=1
id="sample"
name="Sample"
version="1"
author="Publisher"
role="parser"
extensions=["PDF"]
[targets.%s-%s]
entry="parser"
`, runtime.GOOS, runtime.GOARCH)
	checkManager(t, os.WriteFile(filepath.Join(pkg, "plugin.toml"), []byte(manifest), 0644))
	checkManager(t, os.WriteFile(filepath.Join(pkg, "parser"), []byte("original"), 0644))
	return m, pkg
}

func checkManager(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func absent(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("expected %s absent, got %v", path, err)
	}
}
func installed(t *testing.T, m *Manager, pkg string, replace bool) *InstallResult {
	t.Helper()
	r, err := m.Install(t.Context(), pkg, InstallOptions{AllowReplace: replace})
	checkManager(t, err)
	return r
}

func TestManagerLifecycle(t *testing.T) {
	m, pkg := managerFixture(t)
	ctx := t.Context()
	p, err := m.Inspect(ctx, pkg)
	checkManager(t, err)
	absent(t, m.StoreDir)
	absent(t, m.ConfigPath)
	first := installed(t, m, pkg, false)
	if first.Digest != p.Digest || first.FileCount != 2 || first.Conflict {
		t.Fatal(first)
	}
	s, err := m.BeginExecution(ctx, "sample")
	checkManager(t, err)
	defer s.Close()
	if !filepath.IsAbs(s.Command) || s.Command != filepath.Join(m.StoreDir, "installs", first.Instance, "parser") {
		t.Fatal(s.Command)
	}
	checkManager(t, os.WriteFile(filepath.Join(pkg, "parser"), []byte("new"), 0644))
	p, err = m.Inspect(ctx, pkg)
	checkManager(t, err)
	if !p.Upgrade || !p.Conflict || p.Existing.Instance != first.Instance {
		t.Fatal(p)
	}
	if _, err = m.Install(ctx, pkg, InstallOptions{}); err == nil {
		t.Fatal("replaced without authorization")
	}
	checkManager(t, library.UpdateMachinePlugins(ctx, m.ConfigPath, func(cfg *library.MachinePluginsConfig) error {
		e := cfg.Parsers["sample"]
		if !e.IsEnabled() || e.AllowAuto || e.Source != "managed" {
			t.Fatal(e)
		}
		e.Enabled = new(false)
		e.AllowAuto = true
		cfg.Parsers["sample"] = e
		return library.GrantAuto(cfg, pkg, "sample", "by_extension")
	}))
	second := installed(t, m, pkg, true)
	if second.Instance == first.Instance || second.Digest == first.Digest {
		t.Fatal(second)
	}
	cfg, err := library.LoadMachinePlugins(m.ConfigPath)
	checkManager(t, err)
	if cfg.Parsers["sample"].IsEnabled() || !cfg.Parsers["sample"].AllowAuto || len(cfg.AutoGrants) != 0 {
		t.Fatal(cfg)
	}
	if _, err = m.BeginExecution(ctx, "sample"); err == nil {
		t.Fatal("disabled plugin ran")
	}
	data, err := os.ReadFile(s.Command)
	checkManager(t, err)
	if string(data) != "original" {
		t.Fatal("source mutated installed package")
	}
	if err = m.Uninstall(ctx, "sample", true); err == nil {
		t.Fatal("purged running plugin")
	}
	checkManager(t, s.Close())
	checkManager(t, m.CleanupTrash(ctx))
	absent(t, filepath.Dir(s.Command))
	absent(t, filepath.Join(m.StoreDir, "leases", first.Instance+".lock"))
	saved := filepath.Join(s.DataDir, "saved")
	checkManager(t, os.WriteFile(saved, []byte("user data"), 0600))
	checkManager(t, m.Uninstall(ctx, "sample", false))
	_, err = os.Stat(saved)
	checkManager(t, err)
	absent(t, filepath.Join(m.StoreDir, "installs", second.Instance))
	checkManager(t, os.WriteFile(filepath.Join(pkg, "parser"), []byte("foreign"), 0644))
	if _, err = m.Install(ctx, pkg, InstallOptions{AllowReplace: true}); err == nil {
		t.Fatal("inherited foreign data")
	}
	for _, dir := range []string{"staging", "installs"} {
		entries, err := os.ReadDir(filepath.Join(m.StoreDir, dir))
		checkManager(t, err)
		if len(entries) != 0 {
			t.Fatal(entries)
		}
	}
	checkManager(t, os.WriteFile(filepath.Join(pkg, "parser"), []byte("new"), 0644))
	installed(t, m, pkg, false)
	checkManager(t, m.Uninstall(ctx, "sample", true))
	absent(t, s.DataDir)
}

func TestManagerConservativeGC(t *testing.T) {
	m, pkg := managerFixture(t)
	r := installed(t, m, pkg, false)
	ctx := t.Context()
	dir := filepath.Join(m.StoreDir, "installs", r.Instance)
	trash := filepath.Join(m.StoreDir, "trash", "previous")
	checkManager(t, os.Mkdir(trash, 0755))
	checkManager(t, os.Remove(m.ConfigPath))
	checkManager(t, m.CleanupTrash(ctx))
	for _, bad := range []string{"", "[broken"} {
		checkManager(t, os.WriteFile(m.ConfigPath, []byte(bad), 0600))
		if err := m.CleanupTrash(ctx); err == nil {
			t.Fatal("invalid registry accepted")
		}
		for _, path := range []string{dir, trash} {
			_, err := os.Stat(path)
			checkManager(t, err)
		}
	}
	checkManager(t, library.SaveMachinePlugins(m.ConfigPath, library.MachinePluginsConfig{Parsers: map[string]library.MachineParserEntry{}}))
	run := filepath.Join(m.StoreDir, "runs", r.Instance+"_test.json")
	record, err := json.Marshal(RunRecord{Instance: r.Instance, PluginID: "sample", PID: os.Getpid(), StartedAt: time.Now()})
	checkManager(t, err)
	checkManager(t, os.WriteFile(run, record, 0600))
	checkManager(t, m.CleanupTrash(ctx))
	_, err = os.Stat(dir)
	checkManager(t, err)
	absent(t, trash)
	checkManager(t, os.Remove(run))
	unlock, err := AcquireSharedLease(ctx, m.StoreDir, r.Instance)
	checkManager(t, err)
	checkManager(t, m.CleanupTrash(ctx))
	_, err = os.Stat(dir)
	checkManager(t, err)
	unlock()
	checkManager(t, m.CleanupTrash(ctx))
	absent(t, dir)
}

func TestManagerFailurePreservesRegistration(t *testing.T) {
	m, pkg := managerFixture(t)
	r := installed(t, m, pkg, false)
	checkManager(t, os.WriteFile(filepath.Join(m.StoreDir, "data", "sample", ".origin.json"), []byte("{}"), 0600))
	if _, err := m.Install(t.Context(), pkg, InstallOptions{AllowReplace: true}); err == nil {
		t.Fatal("ignored origin mismatch")
	}
	cfg, err := library.LoadMachinePlugins(m.ConfigPath)
	checkManager(t, err)
	entries, err := os.ReadDir(filepath.Join(m.StoreDir, "installs"))
	checkManager(t, err)
	if len(entries) != 1 || entries[0].Name() != r.Instance || cfg.Parsers["sample"].Instance != r.Instance {
		t.Fatal(cfg, entries)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := m.Install(ctx, pkg, InstallOptions{AllowReplace: true}); err == nil {
		t.Fatal("ignored cancellation")
	}
}

func TestManagedZIPAndManualConflict(t *testing.T) {
	m, _ := managerFixture(t)
	pkg := archiveFixture(t)
	ctx := t.Context()
	preview, err := m.Inspect(ctx, pkg)
	checkManager(t, err)
	id := preview.Manifest.ID
	checkManager(t, library.UpdateMachinePlugins(ctx, m.ConfigPath, func(cfg *library.MachinePluginsConfig) error {
		cfg.Parsers[id] = library.MachineParserEntry{Source: "manual", Command: "manual", AllowAuto: true}
		return library.GrantAuto(cfg, t.TempDir(), id, "by_extension")
	}))
	if err := m.Uninstall(ctx, id, true); err == nil {
		t.Fatal("uninstalled manual registration")
	}
	if _, err := m.Install(ctx, pkg, InstallOptions{}); err == nil {
		t.Fatal("overwrote manual registration")
	}
	r := installed(t, m, pkg, true)
	cfg, err := library.LoadMachinePlugins(m.ConfigPath)
	checkManager(t, err)
	if r.Digest != preview.Digest || cfg.Parsers[id].AllowAuto || len(cfg.AutoGrants) != 0 {
		t.Fatal(cfg)
	}
	dir := filepath.Join(m.StoreDir, "installs", r.Instance)
	st, err := os.Stat(dir)
	checkManager(t, err)
	if runtime.GOOS != "windows" && st.Mode().Perm() != 0755 {
		t.Fatal(st.Mode())
	}
	checkManager(t, library.UpdateMachinePlugins(ctx, m.ConfigPath, func(cfg *library.MachinePluginsConfig) error {
		return library.GrantAuto(cfg, t.TempDir(), id, "by_extension")
	}))
	checkManager(t, m.Uninstall(ctx, id, false))
	cfg, err = library.LoadMachinePlugins(m.ConfigPath)
	checkManager(t, err)
	if len(cfg.AutoGrants) != 0 {
		t.Fatal(cfg.AutoGrants)
	}
	absent(t, dir)
}

func TestInstallRejectsExpectedMismatch(t *testing.T) {
	m, pkg := managerFixture(t)
	r := installed(t, m, pkg, false)
	if _, err := m.Install(t.Context(), pkg, InstallOptions{AllowReplace: true, ExpectedID: "other"}); err == nil {
		t.Fatal("expected ID mismatch error")
	}
	if _, err := m.Install(t.Context(), pkg, InstallOptions{AllowReplace: true, ExpectedDigest: "sha256:0000"}); err == nil {
		t.Fatal("expected digest mismatch error")
	}
	cfg, err := library.LoadMachinePlugins(m.ConfigPath)
	checkManager(t, err)
	if cfg.Parsers["sample"].Instance != r.Instance {
		t.Fatalf("existing install mutated on mismatch: %+v", cfg.Parsers["sample"])
	}
}
