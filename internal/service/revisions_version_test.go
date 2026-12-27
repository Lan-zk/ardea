package service_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/service"
)

func TestRejectFutureRevisionsVersion(t *testing.T) {
	t.Setenv("ARDEA_PLUGINS_CONFIG", filepath.Join(t.TempDir(), "plugins.toml"))
	libDir := filepath.Join(t.TempDir(), "lib")
	if _, err := library.Init(libDir); err != nil {
		t.Fatal(err)
	}
	svc, err := service.Open(libDir)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	path := filepath.Join(libDir, "build", "revisions.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"version":3,"books":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = svc.Reindex(t.Context())
	want := "revisions.json version 3 is newer than this Ardea build (supports up to 2): please upgrade Ardea"
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("want error containing %q, got %v", want, err)
	}
}
