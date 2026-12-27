package library

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

func ArchiveSource(lib *Library, srcPath string) (sha256Hex, archivedPath, bookID string, err error) {
	return archiveSource(lib, srcPath, "", filepath.Ext(srcPath))
}

func archiveSource(lib *Library, srcPath, expected, ext string) (string, string, string, error) {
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
	tmpRemoved := false
	defer func() {
		if !tmpRemoved {
			_ = os.Remove(tmp.Name())
		}
	}()
	h := sha256.New()
	if _, err = io.Copy(io.MultiWriter(tmp, h), src); err == nil && runtime.GOOS != "windows" {
		err = tmp.Chmod(0444)
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return "", "", "", err
	}
	sum := fmt.Sprintf("%x", h.Sum(nil))
	if expected != "" && sum != expected {
		return "", "", "", fmt.Errorf("private source SHA-256 mismatch")
	}
	dst := filepath.Join(root, sum[:2], sum+ext)
	if err = os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		return "", "", "", err
	}
	// Publish a complete immutable copy without replacing a concurrent writer.
	// On Windows, unlinking a read-only hard link via os.Remove clears
	// FILE_ATTRIBUTE_READONLY on the shared file record, so remove tmp first
	// and mark dst read-only afterward.
	if err = os.Link(tmp.Name(), dst); err != nil {
		if !os.IsExist(err) {
			return "", "", "", err
		}
		if runtime.GOOS == "windows" {
			_ = os.Remove(tmp.Name())
			tmpRemoved = true
		}
		info, e := os.Lstat(dst)
		if e != nil || !info.Mode().IsRegular() || (runtime.GOOS != "windows" && info.Mode().Perm() != 0444) {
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
		if runtime.GOOS == "windows" && info.Mode().Perm() != 0444 {
			_ = os.Chmod(dst, 0444)
		}
	} else if runtime.GOOS == "windows" {
		_ = os.Remove(tmp.Name())
		tmpRemoved = true
		if err = os.Chmod(dst, 0444); err != nil {
			return "", "", "", err
		}
	}
	return sum, dst, "b_" + sum[:12], nil
}

func NewRevisionID(parserName string) string {
	return fmt.Sprintf("rev_%d_%s", time.Now().UnixNano(), parserName)
}

// PreparePrivateSource gives the parser an isolated input. The caller owns its directory.
func PreparePrivateSource(srcPath, jobDir string) (sha256Hex, privatePath, bookID string, err error) {
	src, err := os.Open(srcPath)
	if err != nil {
		return "", "", "", err
	}
	defer src.Close()
	if jobDir == "" {
		jobDir, err = os.MkdirTemp("", "ardea-input-*")
		if err != nil {
			return "", "", "", err
		}
		defer func() {
			if err != nil {
				os.RemoveAll(jobDir)
			}
		}()
	} else if err = os.MkdirAll(jobDir, 0700); err != nil {
		return "", "", "", err
	}
	path := filepath.Join(jobDir, "input"+filepath.Ext(srcPath))
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", "", "", err
	}
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(f, h), src)
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		os.Remove(path)
		return "", "", "", err
	}
	sum := fmt.Sprintf("%x", h.Sum(nil))
	return sum, path, "b_" + sum[:12], nil
}

// PublishCAS copies across filesystems and verifies the input again after external parsing.
func PublishCAS(lib *Library, privatePath, sha256Hex, ext string) (string, error) {
	if len(sha256Hex) != 64 || filepath.Ext("input"+ext) != ext {
		return "", fmt.Errorf("invalid CAS digest or extension")
	}
	sum, _, _, err := archiveSource(lib, privatePath, sha256Hex, ext)
	if err != nil {
		return "", err
	}
	return filepath.ToSlash(filepath.Join("sources", "sha256", sum[:2], sum+ext)), nil
}
