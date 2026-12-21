package plugins

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

var archiveTOML = fmt.Sprintf(`manifest_version=1
protocol_version=1
id="reader"
name="Reader"
version="1"
role="parser"
extensions=["PDF",".TXT"]
[targets.%s-%s]
entry="bin/parser"
`, runtime.GOOS, runtime.GOARCH)

func TestPackageSchema(t *testing.T) {
	t.Setenv("ARDEA_PLUGINS_CONFIG", filepath.Join(t.TempDir(), "plugins.toml"))
	m, err := DecodeManifest(strings.NewReader(archiveTOML))
	if err != nil || m.TimeoutSec != 1800 || m.Processing != "local" || strings.Join(m.Extensions, ",") != ".pdf,.txt" {
		t.Fatalf("%+v: %v", m, err)
	}
	if _, err := MatchTarget(m, "unknown", "arch"); err == nil {
		t.Fatal("unexpected fallback")
	}
	for _, bad := range []string{"id='con'", "id='" + strings.Repeat("z", 65) + "'", "name=''", "version=''", "manifest_version=3", "protocol_version=0", "role='other'", "extensions=[]", "timeout_sec=0", "timeout_sec=9", "timeout_sec=7201", "processing=''", "env_pass=[]", "post_install='x'", "[targets.any]\nentry='app'", "[targets.other-os]\nentry='../app'", "[targets.other-os]\nentry='${BAD}/app'"} {
		text := archiveTOML
		key, _, _ := strings.Cut(bad, "=")
		if strings.HasPrefix(bad, "[") {
			text += bad
		} else if i := strings.Index(text, "\n"+key+"="); i >= 0 {
			text = text[:i+1] + bad + text[i+1+strings.IndexByte(text[i+1:], '\n'):]
		} else {
			text = bad + "\n" + text
		}
		if _, err := DecodeManifest(strings.NewReader(text)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

func archiveFixture(t *testing.T, extra ...string) string {
	t.Helper()
	name := filepath.Join(t.TempDir(), "reader.ardea-plugin")
	f, err := os.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	w := zip.NewWriter(f)
	add := func(path, content string, mode os.FileMode) {
		h := &zip.FileHeader{Name: path}
		h.SetMode(mode)
		entry, err := w.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(entry, content); err != nil {
			t.Fatal(err)
		}
	}
	add("bin/parser", "run", 0600)
	add("plugin.toml", archiveTOML, 0777)
	for _, p := range extra {
		switch p {
		case "link":
			add(p, "plugin.toml", os.ModeSymlink)
		case "fifo":
			add(p, "", os.ModeNamedPipe)
		default:
			add(p, "", 0644)
		}
	}
	if err := errors.Join(w.Close(), f.Close()); err != nil {
		t.Fatal(err)
	}
	return name
}

func TestPackageUnsafeArchive(t *testing.T) {
	t.Setenv("ARDEA_PLUGINS_CONFIG", filepath.Join(t.TempDir(), "plugins.toml"))
	for _, p := range []string{"link", "fifo", "../x", "/tmp/x", "bin/../x", "C:/x", "\\\\server\\x", "a\\b", "foo:bar", "x/CON", "NUL.txt", "X/aux.", "prn", "COM1", "lPt9.exe", "x ", "x.", "x\ny", "bin/parser", "bin/Parser", "Bin/helper", "bin", "bin/parser/file", "plugin.toml", "bin/parſer"} {
		if _, err := readPackage(t.Context(), archiveFixture(t, p), t.TempDir()); err == nil {
			t.Errorf("accepted %q", p)
		}
	}
}

func TestPackageDirectoryAndZIP(t *testing.T) {
	t.Setenv("ARDEA_PLUGINS_CONFIG", filepath.Join(t.TempDir(), "plugins.toml"))
	zipPath := archiveFixture(t)
	staging := t.TempDir()
	preview, err := readPackage(t.Context(), zipPath, "")
	if err != nil {
		t.Fatal(err)
	}
	extracted, err := readPackage(t.Context(), zipPath, staging)
	if err != nil {
		t.Fatal(err)
	}
	dir, err := readPackage(t.Context(), staging, "")
	if err != nil {
		t.Fatal(err)
	}
	if preview.Digest != dir.Digest || preview.Digest != extracted.Digest || dir.FileCount != 2 || dir.TotalBytes != int64(len(archiveTOML)+3) || !strings.HasPrefix(dir.Digest, "sha256:") {
		t.Fatalf("%+v %+v", preview, dir)
	}
	if runtime.GOOS != "windows" {
		for path, mode := range map[string]os.FileMode{"bin": 0755, "bin/parser": 0755, "plugin.toml": 0644} {
			st, err := os.Stat(filepath.Join(staging, path))
			if err != nil || st.Mode().Perm() != mode {
				t.Fatalf("%s: %v %v", path, st, err)
			}
		}
		if err := os.Symlink("bin", filepath.Join(staging, "linked")); err != nil {
			t.Fatal(err)
		}
		if _, err := readPackage(t.Context(), filepath.Join(staging, "linked")+"/", ""); err == nil || !strings.Contains(err.Error(), "expected a directory") {
			t.Fatalf("symlink package root: %v", err)
		}
		if _, err := readPackage(t.Context(), staging, ""); err == nil {
			t.Fatal("directory symlink accepted")
		}
	}
}

func TestPackageLimits(t *testing.T) {
	t.Setenv("ARDEA_PLUGINS_CONFIG", filepath.Join(t.TempDir(), "plugins.toml"))
	if _, err := readPackage(t.Context(), archiveFixture(t, make([]string, maxFiles)...), ""); err == nil || !strings.Contains(err.Error(), "too many") {
		t.Fatalf("file count: %v", err)
	}
	files := []packageFile{{name: "binary", size: maxFileBytes + 1}}
	if _, err := copyPackage(t.Context(), files, ""); err == nil || !strings.Contains(err.Error(), "size") {
		t.Fatalf("single size: %v", err)
	}
	files[0] = packageFile{name: "plugin.toml", size: maxManifestBytes + 1}
	if _, err := copyPackage(t.Context(), files, ""); err == nil || !strings.Contains(err.Error(), "size") {
		t.Fatalf("manifest size: %v", err)
	}
	files[0].size = 1
	for i := range 4 {
		files = append(files, packageFile{name: fmt.Sprint(i), size: maxFileBytes})
	}
	if _, err := copyPackage(t.Context(), files, ""); err == nil || !strings.Contains(err.Error(), "size") {
		t.Fatalf("total size: %v", err)
	}
	item := packageFile{size: 1, open: func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader("longer")), nil }}
	if err := copyFile(t.Context(), item, nil, io.Discard); err == nil {
		t.Fatal("accepted size mismatch")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := copyFile(ctx, item, nil, io.Discard); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
