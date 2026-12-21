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

func TestPrivateSourceAndCAS(t *testing.T) {
	lib := &Library{Root: t.TempDir()}
	src := filepath.Join(t.TempDir(), "source.md")
	if err := os.WriteFile(src, []byte("abc"), 0600); err != nil {
		t.Fatal(err)
	}
	sha, input, id, err := PreparePrivateSource(src, filepath.Join(t.TempDir(), "job"))
	if err != nil || filepath.Base(input) != "input.md" || id != "b_ba7816bf8f01" {
		t.Fatal(input, id, err)
	}
	if _, err = os.Stat(filepath.Join(lib.Root, "sources")); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err = os.WriteFile(src, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	rel, err := PublishCAS(lib, input, sha, ".md")
	if err != nil || rel != "sources/sha256/ba/"+sha+".md" {
		t.Fatal(rel, err)
	}
	dst := filepath.Join(lib.Root, rel)
	info, err := os.Stat(dst)
	if err != nil || info.Mode().Perm() != 0444 {
		t.Fatal(info, err)
	}
	if err = os.Remove(dst); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(dst, []byte("corrupt"), 0444); err != nil {
		t.Fatal(err)
	}
	if _, err = PublishCAS(lib, input, sha, ".md"); err == nil {
		t.Fatal("accepted corrupt CAS")
	}
	if _, err = PublishCAS(lib, src, sha, ".txt"); err == nil {
		t.Fatal("accepted modified input")
	}
}
