package library

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

func ArchiveSource(lib *Library, srcPath string) (sha256Hex, archivedPath, bookID string, err error) {
	src, err := os.Open(srcPath)
	if err != nil {
		return "", "", "", err
	}
	defer src.Close()
	root := filepath.Join(lib.Root, "sources", "sha256")
	if err = os.MkdirAll(root, 0755); err != nil {
		return "", "", "", err
	}
	tmp, err := os.CreateTemp(root, ".archive-*")
	if err != nil {
		return "", "", "", err
	}
	defer os.Remove(tmp.Name())
	h := sha256.New()
	if _, err = io.Copy(io.MultiWriter(tmp, h), src); err == nil {
		err = tmp.Chmod(0444)
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return "", "", "", err
	}
	sum := fmt.Sprintf("%x", h.Sum(nil))
	dst := filepath.Join(root, sum[:2], sum+filepath.Ext(srcPath))
	if err = os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		return "", "", "", err
	}
	// Publish a complete immutable copy without replacing a concurrent writer.
	if err = os.Link(tmp.Name(), dst); err != nil {
		if !os.IsExist(err) {
			return "", "", "", err
		}
		info, e := os.Lstat(dst)
		if e != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0444 {
			return "", "", "", fmt.Errorf("invalid archive entry %s", dst)
		}
		existingFile, e := os.Open(dst)
		if e != nil {
			return "", "", "", fmt.Errorf("verify archive entry %s: %w", dst, e)
		}
		eh := sha256.New()
		_, copyErr := io.Copy(eh, existingFile)
		_ = existingFile.Close()
		if copyErr != nil {
			return "", "", "", fmt.Errorf("hash archive entry %s: %w", dst, copyErr)
		}
		if got := fmt.Sprintf("%x", eh.Sum(nil)); got != sum {
			return "", "", "", fmt.Errorf("corrupted archive entry %s: sha256 %s != %s", dst, got, sum)
		}
	}
	return sum, dst, "b_" + sum[:12], nil
}

func NewRevisionID(parserName string) string {
	return fmt.Sprintf("rev_%d_%s", time.Now().UnixNano(), parserName)
}
