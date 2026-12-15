package library

import (
	"os"
	"path/filepath"
	"testing"
)

func TestArchiveSource(t *testing.T) {
	lib := &Library{Root: t.TempDir()}
	src := filepath.Join(lib.Root, "book.txt")
	if err := os.WriteFile(src, []byte("abc"), 0644); err != nil {
		t.Fatal(err)
	}
	const digest = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
	var prev os.FileInfo
	for range 2 {
		sum, path, id, err := ArchiveSource(lib, src)
		if err != nil || sum != digest || path != filepath.Join(lib.Root, "sources", "sha256", "ba", digest+".txt") || id != "b_ba7816bf8f01" {
			t.Fatal(sum, path, id, err)
		}
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != 0444 || prev != nil && !os.SameFile(prev, info) {
			t.Fatal(info, err)
		}
		prev = info
		data, err := os.ReadFile(path)
		if err != nil || string(data) != "abc" {
			t.Fatal(data, err)
		}
	}
}
