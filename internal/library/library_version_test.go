package library_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Lan-zk/ardea/internal/library"
)

func TestLoadDiskConfigVersionGuard(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		name    string
		version int
		wantErr string
	}{
		{"missing", 0, ""},
		{"current", library.CurrentConfigVersion, ""},
		{"future", library.CurrentConfigVersion + 1, "ardea.toml version 2 is newer than this Ardea build (supports up to 1): please upgrade Ardea"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(dir, tc.name+".toml")
			body := ""
			if tc.version > 0 {
				body = "version = " + fmt.Sprint(tc.version) + "\n"
			}
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			cfg, err := library.LoadDiskConfig(path)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("want error containing %q, got %v", tc.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("LoadDiskConfig: %v", err)
			}
			if cfg.Version != library.CurrentConfigVersion {
				t.Fatalf("version = %d, want %d", cfg.Version, library.CurrentConfigVersion)
			}
		})
	}
}

func TestLoadSchemaWikiVersionGuard(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		name    string
		version int
		wantErr string
	}{
		{"missing", 0, ""},
		{"current", library.CurrentWikiSchemaVersion, ""},
		{"future", library.CurrentWikiSchemaVersion + 1, "schema/wiki.toml version 2 is newer than this Ardea build (supports up to 1): please upgrade Ardea"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(dir, tc.name+".toml")
			body := ""
			if tc.version > 0 {
				body = "version = " + fmt.Sprint(tc.version) + "\n"
			}
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			cfg, err := library.LoadSchemaWiki(path)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("want error containing %q, got %v", tc.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("LoadSchemaWiki: %v", err)
			}
			if cfg.Version != library.CurrentWikiSchemaVersion {
				t.Fatalf("version = %d, want %d", cfg.Version, library.CurrentWikiSchemaVersion)
			}
		})
	}
}
