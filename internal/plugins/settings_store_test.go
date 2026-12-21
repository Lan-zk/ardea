package plugins

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Lan-zk/ardea/internal/library"
)

func configuredFixture(t *testing.T) (*Manager, string) {
	t.Helper()
	m, pkg := managerFixture(t)
	path := filepath.Join(pkg, "plugin.toml")
	b, err := os.ReadFile(path)
	checkManager(t, err)
	manifest := strings.Replace(string(b), "manifest_version=1", "manifest_version=2\nprocessing='remote_service'", 1) + `
[[settings]]
key="endpoint"
type="url"
label="Endpoint"
default="https://A.example:443/api/"
required=true
[[settings]]
key="token"
type="secret"
label="Token"
[[settings]]
key="count"
type="int"
label="Count"
default=1
`
	checkManager(t, os.WriteFile(path, []byte(manifest), 0644))
	installed(t, m, pkg, false)
	view, err := m.SaveSettings(t.Context(), "sample", SaveSettingsInput{Values: map[string]any{"count": 0}, Secrets: map[string]string{"token": "fictional-credential"}})
	checkManager(t, err)
	data, err := json.Marshal(view)
	checkManager(t, err)
	if view.ConfigStatus != "ready" || view.SecretStatus["token"] != "set" || view.ConfigRev != 1 || bytes.Contains(data, []byte("fictional-credential")) || view.RuntimeSettingsJSON != nil || view.SecretValues != nil {
		t.Fatal("invalid settings view")
	}
	return m, pkg
}

func TestSettingsScopeAndSnapshot(t *testing.T) {
	m, _ := configuredFixture(t)
	ctx := t.Context()
	dir := t.TempDir()
	checkManager(t, library.UpdateMachinePlugins(ctx, m.ConfigPath, func(cfg *library.MachinePluginsConfig) error {
		e := cfg.Parsers["sample"]
		e.AllowAuto = true
		cfg.Parsers["sample"] = e
		return library.GrantAutoScoped(cfg, dir, "sample", "by_extension", ".pdf")
	}))
	entered := make(chan struct{})
	proceed := make(chan struct{})
	type result struct {
		s   *ExecSession
		err error
	}
	done := make(chan result, 1)
	go func() {
		session, err := m.BeginExecution(ctx, "sample", func(e library.MachineParserEntry, ev *EvaluatedSettings) error {
			close(entered)
			<-proceed
			if e.ConfigRev != 1 || !library.HasValidAutoGrantScoped(*ev.Registry, dir, "sample", "by_extension", ".pdf") {
				t.Error("authorization outside snapshot")
			}
			return nil
		})
		done <- result{session, err}
	}()
	select {
	case <-entered:
	case r := <-done:
		t.Fatal("execution failed before authorization", r.err)
	}
	saved := make(chan error, 2)
	change := func() {
		_, err := m.SaveSettings(ctx, "sample", SaveSettingsInput{ExpectedConfigRev: 1, Values: map[string]any{"endpoint": "https://b.example/"}})
		saved <- err
	}
	go change()
	go change()
	close(proceed)
	r := <-done
	checkManager(t, r.err)
	defer r.s.Close()
	if a, b := <-saved, <-saved; (a == nil) == (b == nil) {
		t.Fatal("expected one revision conflict", a, b)
	}
	if r.s.ConfigRev != 1 || !r.s.HasSecrets || !bytes.Contains(r.s.RuntimeSettingsJSON, []byte("https://a.example/api/")) || !bytes.Contains(r.s.RuntimeSettingsJSON, []byte("fictional-credential")) {
		t.Fatal("mixed execution snapshot")
	}
	v, err := m.GetSettingsView(ctx, "sample")
	checkManager(t, err)
	if v.SecretStatus["token"] != "detached" || v.ConfigRev != 2 {
		t.Fatal("did not detach")
	}
	second, err := m.BeginExecution(ctx, "sample", func(library.MachineParserEntry, *EvaluatedSettings) error { return nil })
	checkManager(t, err)
	defer second.Close()
	if second.HasSecrets || bytes.Contains(second.RuntimeSettingsJSON, []byte("token")) {
		t.Fatal("detached secret leaked")
	}
	for _, kind := range []string{"config", "secrets"} {
		absent(t, filepath.Join(m.StoreDir, kind, "sample", "1.json"))
	}
	_, err = m.SaveSettings(ctx, "sample", SaveSettingsInput{ExpectedConfigRev: 2, UnsetKeys: []string{"endpoint"}})
	checkManager(t, err)
	cfg, err := library.LoadMachinePlugins(m.ConfigPath)
	checkManager(t, err)
	if len(cfg.AutoGrants) != 0 || cfg.Parsers["sample"].ConfigTrustDigest != r.s.ConfigTrustDigest {
		t.Fatal("A-B-A restored authorization")
	}
}

func TestSettingsLifecycle(t *testing.T) {
	m, pkg := configuredFixture(t)
	ctx := t.Context()
	installed(t, m, pkg, true)
	v, err := m.GetSettingsView(ctx, "sample")
	checkManager(t, err)
	if v.SecretStatus["token"] != "set" || v.ConfigRev != 1 {
		t.Fatal("lost identical artifact settings")
	}
	for _, path := range []string{m.ConfigPath, filepath.Join(m.StoreDir, "config", "sample", "1.json")} {
		data, err := os.ReadFile(path)
		checkManager(t, err)
		if bytes.Contains(data, []byte("fictional-credential")) {
			t.Fatal("plaintext in public file")
		}
	}
	checkManager(t, os.WriteFile(filepath.Join(pkg, "parser"), []byte("new artifact"), 0644))
	installed(t, m, pkg, true)
	v, err = m.GetSettingsView(ctx, "sample")
	checkManager(t, err)
	if v.SecretStatus["token"] != "detached" || v.Values["count"] != int64(0) {
		t.Fatal("incorrect upgrade migration")
	}
	_, err = m.SaveSettings(ctx, "sample", SaveSettingsInput{ExpectedConfigRev: v.ConfigRev, Secrets: map[string]string{"token": "fictional-credential"}})
	checkManager(t, err)
	path := filepath.Join(pkg, "plugin.toml")
	data, err := os.ReadFile(path)
	checkManager(t, err)
	checkManager(t, os.WriteFile(path, bytes.Replace(data, []byte(`type="secret"`), []byte(`type="string"`), 1), 0644))
	installed(t, m, pkg, true)
	v, err = m.GetSettingsView(ctx, "sample")
	checkManager(t, err)
	if _, ok := v.Values["token"]; ok {
		t.Fatal("secret migrated into string")
	}
	checkManager(t, m.RegisterManualPlugin(ctx, "sample", library.MachineParserEntry{Command: "fake"}))
	for _, kind := range []string{"config", "secrets"} {
		absent(t, filepath.Join(m.StoreDir, kind, "sample"))
	}
}

func TestSettingsCorruptionAndPrivateStorage(t *testing.T) {
	m, _ := configuredFixture(t)
	ctx := t.Context()
	path := filepath.Join(m.StoreDir, "secrets", "sample", "1.json")
	if runtime.GOOS != "windows" {
		for p, mode := range map[string]os.FileMode{path: 0600, filepath.Dir(path): 0700, filepath.Dir(filepath.Dir(path)): 0700} {
			info, err := os.Stat(p)
			checkManager(t, err)
			if info.Mode().Perm() != mode {
				t.Fatal("wrong mode", p)
			}
		}
		checkManager(t, os.Chmod(path, 0644))
		if _, err := m.BeginExecution(ctx, "sample", func(library.MachineParserEntry, *EvaluatedSettings) error { return nil }); err == nil {
			t.Fatal("accepted public credentials")
		}
		checkManager(t, os.Chmod(path, 0600))
	}
	checkManager(t, os.WriteFile(path, []byte("{"), 0600))
	v, err := m.GetSettingsView(ctx, "sample")
	checkManager(t, err)
	if v.ConfigStatus != "invalid" {
		t.Fatal("accepted corrupt credentials")
	}
	checkManager(t, m.RegisterManualPlugin(ctx, "other", library.MachineParserEntry{Command: "fake"}))
	s, err := m.BeginExecution(ctx, "other")
	checkManager(t, err)
	checkManager(t, s.Close())
	checkManager(t, m.Uninstall(ctx, "sample", false))
	absent(t, filepath.Dir(path))
}

func TestSettingsForeignReplacement(t *testing.T) {
	m, pkg := configuredFixture(t)
	ctx := t.Context()
	if _, err := m.BeginExecution(ctx, "sample", nil); err == nil {
		t.Fatal("v2 credentials available without authorization")
	}
	file := filepath.Join(pkg, "plugin.toml")
	data, err := os.ReadFile(file)
	checkManager(t, err)
	checkManager(t, os.WriteFile(file, bytes.Replace(data, []byte("Publisher"), []byte("Other"), 1), 0644))
	installed(t, m, pkg, true)
	v, err := m.GetSettingsView(ctx, "sample")
	checkManager(t, err)
	if v.ConfigRev != 0 || v.Values["count"] != int64(1) || v.SecretStatus["token"] != "unset" {
		t.Fatal("foreign replacement inherited settings")
	}
	for _, kind := range []string{"config", "secrets"} {
		absent(t, filepath.Join(m.StoreDir, kind, "sample"))
	}
}

func TestSettingsRejectLinkedStorage(t *testing.T) {
	m, _ := configuredFixture(t)
	if runtime.GOOS == "windows" {
		t.Skip("symlink fixture requires privileges")
	}
	dir := filepath.Join(m.StoreDir, "secrets", "sample")
	moved := filepath.Join(m.StoreDir, "secrets", "saved")
	checkManager(t, os.Rename(dir, moved))
	checkManager(t, os.Symlink(moved, dir))
	v, err := m.GetSettingsView(t.Context(), "sample")
	checkManager(t, err)
	if v.ConfigStatus != "invalid" {
		t.Fatal("accepted linked credential directory")
	}
	if _, err := m.SaveSettings(t.Context(), "sample", SaveSettingsInput{ExpectedConfigRev: 1, Secrets: map[string]string{"token": "new-test-value"}}); err == nil {
		t.Fatal("wrote through symlink")
	}
	absent(t, filepath.Join(moved, "2.json"))
}
