package plugins

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

const settingsExample = `
[[settings]]
key="mode"
type="select"
label="Mode"
default="offline"
required=true
options=[{value="offline",label="Offline",processing="local"},{value="online",label="Online",processing="remote_service"}]

[[settings]]
key="endpoint"
type="url"
label="Endpoint"
default="https://EXAMPLE.org:443/A%2fb/"
show_when={key="mode",values=["online"]}

[[settings]]
key="advanced"
type="bool"
label="Advanced"
default=false
required=true
show_when={key="mode",values=["online"]}

[[settings]]
key="token"
type="secret"
label="Token"
required=true
show_when={key="advanced",values=["false"]}

[[settings]]
key="limit"
type="int"
label="Limit"
min=0
max=10
default=0
required=true
`

func TestSettingsSchema(t *testing.T) {
	t.Setenv("ARDEA_PLUGINS_CONFIG", filepath.Join(t.TempDir(), "plugins.toml"))
	base := strings.Replace(archiveTOML, "manifest_version=1", "manifest_version=2", 1)
	for _, good := range []string{base, base + settingsExample} {
		if _, err := DecodeManifest(strings.NewReader(good)); err != nil {
			t.Fatal(err)
		}
	}
	for _, bad := range []string{
		archiveTOML + settingsExample,
		"settings=[]\n" + archiveTOML,
		base + strings.Replace(settingsExample, `key="token"`, `key="advanced"`, 1),
		base + strings.Replace(settingsExample, `type="secret"`, "type='secret'\ndefault='x'", 1),
		base + strings.Replace(settingsExample, `key="advanced",values`, `key="token",values`, 1),
		base + strings.Replace(settingsExample, `values=["false"]`, `values=["other"]`, 1),
		base + strings.Replace(settingsExample, `processing="local"`, `processing="unknown"`, 1),
		base + strings.Replace(settingsExample, `,processing="local"`, "", 1),
		base + strings.Replace(settingsExample, `required=true`, "", 1),
		base + strings.Replace(settingsExample, `max=10`, "max=nan", 1),
		base + strings.Replace(settingsExample, `max=10`, "max=9007199254740992", 1),
		base + strings.Replace(settingsExample, `max=10`, "max=-1", 1),
		base + strings.Replace(settingsExample, `default=0`, "default=false", 1),
		base + strings.Replace(settingsExample, `default=0`, "default=11", 1),
		base + strings.Replace(settingsExample, `default=0`, "readonly=true", 1),
		base + strings.Replace(settingsExample, `default=0`, "readonly=false", 1),
		base + strings.Replace(settingsExample, `default=0`, `path_kind=""`, 1),
		base + strings.Replace(strings.Replace(settingsExample, `processing="local"`, `processing=""`, 1), `processing="remote_service"`, `processing=""`, 1),
		base + strings.Replace(settingsExample, `default=0`, "unknown=true", 1),
	} {
		if _, err := DecodeManifest(strings.NewReader(bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestSettingsEvaluation(t *testing.T) {
	t.Setenv("ARDEA_PLUGINS_CONFIG", filepath.Join(t.TempDir(), "plugins.toml"))
	m, err := DecodeManifest(strings.NewReader(strings.Replace(archiveTOML, "manifest_version=1", "manifest_version=2", 1) + settingsExample))
	if err != nil {
		t.Fatal(err)
	}
	values := map[string]any{"advanced": false, "endpoint": "https://EXAMPLE.org:443/A%2fb/"}
	e := EvaluateSettings(m, values, nil, "artifact")
	if e.ConfigStatus != "ready" || e.Visible["token"] || string(e.RuntimeSettingsJSON) != `{"values":{"limit":0,"mode":"offline"},"version":1}` {
		t.Fatalf("%+v", e)
	}
	values["mode"] = "online"
	e = EvaluateSettings(m, values, nil, "artifact")
	if e.ConfigStatus != "incomplete" || !e.Visible["token"] || e.Values["advanced"] != false || len(e.ActiveEndpoints) != 1 || e.ActiveEndpoints[0] != "https://example.org/A%2fb/" {
		t.Fatalf("%+v", e)
	}
	secrets := map[string]SecretRecord{"token": {Value: "test-credential", ArtifactDigest: "artifact", CredentialScopeDigest: e.CredentialScopeDigest}}
	e = EvaluateSettings(m, values, secrets, "artifact")
	public, err := json.Marshal(e)
	if err != nil || strings.Contains(string(public), "test-credential") || e.ConfigStatus != "ready" || !strings.Contains(string(e.RuntimeSettingsJSON), "test-credential") {
		t.Fatal("credential visibility")
	}
	for _, digest := range []string{"upgrade", "artifact"} {
		if digest == "artifact" {
			values["endpoint"] = "https://example.org/B/"
		}
		next := EvaluateSettings(m, values, secrets, digest)
		if !next.Detached["token"] || next.ConfigStatus != "incomplete" || len(next.SecretValues) > 0 || strings.Contains(string(next.RuntimeSettingsJSON), "test-credential") {
			t.Fatal("credential not detached")
		}
		if (next.ConfigTrustDigest == e.ConfigTrustDigest) != (digest == "upgrade") {
			t.Fatal("unexpected trust digest")
		}
	}
	values["endpoint"] = "https://example.org/A%2fb/"
	values["mode"] = "offline"
	if e := EvaluateSettings(m, values, secrets, "artifact"); len(e.SecretValues) != 0 || e.Visible["token"] || len(e.ActiveEndpoints) > 0 {
		t.Fatal("hidden descendant exposed")
	}
	for _, version := range []int{1, 2} {
		e := EvaluateSettings(PackageManifest{ManifestVersion: version, Processing: "local"}, nil, nil, "artifact")
		if (e.ConfigTrustDigest != "") != (version == 2) || e.RuntimeSettingsJSON != nil || e.ConfigStatus != "not_applicable" {
			t.Fatalf("unexpected v%d trust or runtime state", version)
		}
	}
	if e := EvaluateSettings(PackageManifest{Processing: "remote_service"}, nil, nil, "artifact"); e.ConfigStatus != "incomplete" || e.RuntimeSettingsJSON != nil {
		t.Fatal("missing endpoint")
	}
}

func TestSettingURL(t *testing.T) {
	t.Setenv("ARDEA_PLUGINS_CONFIG", filepath.Join(t.TempDir(), "plugins.toml"))
	for _, tc := range []struct{ in, mode, want string }{
		{"HTTP://LOCALHOST:80/abc/", "local_service", "http://localhost/abc/"},
		{"https://[::1]:8443", "local_service", "https://[::1]:8443"},
		{"https://HOST:443/A%2fb/中", "remote_service", "https://host/A%2fb/中"},
		{"https://HOST:443/A%2fb/", "remote_service", "https://host/A%2fb/"},
		{"http://HOST:8080", "remote_service", "http://host:8080"},
		{"https://host", "local_service", ""},
		{"http://127.0.0.1", "remote_service", ""},
		{"http://[::1]", "remote_service", ""},
	} {
		got, tls, err := NormalizeSettingURL(tc.in, tc.mode)
		if (err == nil) != (tc.want != "") || got != tc.want || tls != strings.HasPrefix(tc.want, "https:") {
			t.Errorf("%s: %s %v", tc.in, got, err)
		}
	}
	for _, bad := range []string{"", "ftp://example.org", "https://", "https://a:", "https://a:0", "https://a:65536", "https://user@example.org", "https://a?", "https://a#b", "https://a/\t", "https://a:1:80", "https://a:xx"} {
		if _, _, err := NormalizeSettingURL(bad, "remote_service"); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestSettingsRuntimeValidation(t *testing.T) {
	t.Setenv("ARDEA_PLUGINS_CONFIG", filepath.Join(t.TempDir(), "plugins.toml"))
	bound := 1.5
	m := PackageManifest{ManifestVersion: 2, Processing: "local_service", Settings: []SettingSpec{
		{Key: "directory", Label: "Directory", Type: "path", PathKind: "dir", Required: true},
		{Key: "file", Label: "File", Type: "path", PathKind: "file", Required: true},
		{Key: "url", Label: "URL", Type: "url", Readonly: true, Default: "http://localhost:80/"},
		{Key: "weight", Label: "Weight", Type: "number", Max: &bound},
	}}
	valid := map[string]any{"directory": t.TempDir(), "file": "settings_schema_test.go", "weight": bound}
	if err := validateSettings(m); err != nil {
		t.Fatal(err)
	}
	if e := EvaluateSettings(m, valid, nil, "artifact"); e.ConfigStatus != "ready" || e.Values["url"] != "http://localhost/" {
		t.Fatalf("%+v", e)
	}
	for key, bad := range map[string]any{"directory": valid["file"], "file": valid["directory"], "url": "http://localhost:81/", "weight": 2} {
		saved := valid[key]
		valid[key] = bad
		e := EvaluateSettings(m, valid, nil, "artifact")
		if e.ConfigStatus != "invalid" || e.Errors[key] == "" || e.Values[key] != nil {
			t.Fatalf("%s: %+v", key, e)
		}
		if saved == nil {
			delete(valid, key)
		} else {
			valid[key] = saved
		}
	}
}
