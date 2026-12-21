package plugins

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"unicode"
)

const (
	// The TOML decoder buffers its input. Keep metadata separate from the binary payload budget.
	maxManifestBytes = 4 << 20
	maxFiles         = 5000
	maxFileBytes     = 512 << 20
	maxTotalBytes    = 2 << 30
)

type packageFile struct {
	name string
	size int64
	open func() (io.ReadCloser, error) // nil for directories
}

func readPackage(ctx context.Context, pkgPath, staging string) (*InstallPreview, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// A trailing separator would make Lstat follow a directory symlink.
	pkgPath = filepath.Clean(pkgPath)
	info, err := os.Lstat(pkgPath)
	if err != nil {
		return nil, err
	}
	var files []packageFile
	switch {
	case info.IsDir():
		source, err := os.OpenRoot(pkgPath)
		if err != nil {
			return nil, err
		}
		defer source.Close()
		err = fs.WalkDir(source.FS(), ".", func(name string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if name == "." {
				return nil
			}
			if len(files) >= maxFiles {
				return fmt.Errorf("too many package entries")
			}
			info, err := source.Lstat(name)
			if err != nil {
				return err
			}
			item := packageFile{name: name}
			if info.Mode().IsRegular() {
				item.size = info.Size()
				item.open = func() (io.ReadCloser, error) {
					f, err := source.Open(name)
					if err != nil {
						return nil, err
					}
					actual, err := f.Stat()
					if err != nil || !os.SameFile(info, actual) {
						f.Close()
						return nil, fmt.Errorf("source changed: %q", name)
					}
					return f, nil
				}
			} else if !info.IsDir() {
				return fmt.Errorf("unsupported package file %q", name)
			}
			files = append(files, item)
			return nil
		})
		if err != nil {
			return nil, err
		}
	case info.Mode().IsRegular() && (strings.EqualFold(filepath.Ext(pkgPath), ".zip") || strings.EqualFold(filepath.Ext(pkgPath), ".ardea-plugin")):
		z, err := zip.OpenReader(pkgPath)
		if err != nil {
			return nil, err
		}
		defer z.Close()
		if len(z.File) > maxFiles {
			return nil, fmt.Errorf("too many package entries")
		}
		for _, f := range z.File {
			item := packageFile{name: strings.TrimSuffix(f.Name, "/")}
			switch f.Mode().Type() {
			case os.ModeDir:
				if f.UncompressedSize64 != 0 {
					return nil, fmt.Errorf("non-empty directory entry %q", f.Name)
				}
			case 0:
				if f.UncompressedSize64 > maxFileBytes {
					return nil, fmt.Errorf("oversized package file %q", f.Name)
				}
				item.size = int64(f.UncompressedSize64)
				item.open = f.Open
			default:
				return nil, fmt.Errorf("unsupported package file %q", f.Name)
			}
			files = append(files, item)
		}
	default:
		return nil, fmt.Errorf("expected a directory, .zip or .ardea-plugin")
	}
	return copyPackage(ctx, files, staging)
}

// Canonicalize each Unicode simple-fold cycle, including non-ASCII aliases.
func foldPath(name string) string {
	return strings.Map(func(r rune) rune {
		smallest := r
		for next := unicode.SimpleFold(r); next != r; next = unicode.SimpleFold(next) {
			smallest = min(smallest, next)
		}
		return smallest
	}, name)
}

func copyPackage(ctx context.Context, files []packageFile, staging string) (*InstallPreview, error) {
	slices.SortFunc(files, func(a, b packageFile) int { return strings.Compare(a.name, b.name) })
	// Sorting puts explicit parents before children. Register implicit parents too,
	// so e.g. Bin/a and bin/b conflict even without directory entries.
	seen := make(map[string]string)
	dirs := make(map[string]bool)
	var total int64
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := validatePackagePath(f.name); err != nil {
			return nil, err
		}
		if len(f.name) > 4096 {
			return nil, fmt.Errorf("package path too long")
		}
		for name := f.name; name != "."; name = path.Dir(name) {
			key := foldPath(name)
			if prev, ok := seen[key]; ok {
				if name == f.name || prev != name || !dirs[name] {
					return nil, fmt.Errorf("conflicting package path %q", name)
				}
				break
			}
			if len(seen) >= maxFiles {
				return nil, fmt.Errorf("too many package entries")
			}
			seen[key] = name
			dirs[name] = name != f.name || f.open == nil
		}
		if f.name == "plugin.toml" && f.size > maxManifestBytes {
			return nil, fmt.Errorf("plugin.toml size exceeds limit")
		}
		total += f.size
		if f.size > maxFileBytes || total > maxTotalBytes {
			return nil, fmt.Errorf("package size exceeds limit")
		}
	}
	if _, ok := dirs["plugin.toml"]; !ok || dirs["plugin.toml"] {
		return nil, fmt.Errorf("missing plugin.toml")
	}
	var dst *os.Root
	if staging != "" {
		var err error
		dst, err = os.OpenRoot(staging)
		if err != nil {
			return nil, err
		}
		defer dst.Close()
		for name, dir := range dirs {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if dir {
				if err := dst.MkdirAll(name, 0755); err != nil {
					return nil, err
				}
				if err := dst.Chmod(name, 0755); err != nil {
					return nil, err
				}
			}
		}
	}
	p := &InstallPreview{}
	digest := sha256.New()
	var manifest bytes.Buffer
	for _, f := range files {
		if f.open == nil {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		// The path terminator and content size make file boundaries unambiguous.
		fmt.Fprintf(digest, "%s\x00%d\x00", f.name, f.size)
		var out io.Writer = digest
		if f.name == "plugin.toml" {
			out = io.MultiWriter(out, &manifest)
		}
		if err := copyFile(ctx, f, dst, out); err != nil {
			return nil, fmt.Errorf("%s: %w", f.name, err)
		}
		p.FileCount++
		p.TotalBytes += f.size
	}
	m, err := DecodeManifest(&manifest)
	if err != nil {
		return nil, err
	}
	target, err := MatchTarget(m, runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return nil, err
	}
	if dir, ok := dirs[target.Entry]; !ok || dir {
		return nil, fmt.Errorf("missing regular entry %q", target.Entry)
	}
	if dst != nil {
		if err := dst.Chmod(target.Entry, 0755); err != nil {
			return nil, err
		}
	}
	p.Manifest = m
	p.Entry = target.Entry
	p.Digest = fmt.Sprintf("sha256:%x", digest.Sum(nil))
	return p, ctx.Err()
}

type packageReader struct {
	ctx context.Context
	r   io.Reader
}

func (r packageReader) Read(b []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(b)
}

func copyFile(ctx context.Context, item packageFile, dst *os.Root, out io.Writer) error {
	src, err := item.open()
	if err != nil {
		return err
	}
	defer src.Close()
	var file *os.File
	if dst != nil {
		file, err = dst.OpenFile(item.name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
		if err != nil {
			return err
		}
		if err := file.Chmod(0644); err != nil {
			file.Close()
			return err
		}
		out = io.MultiWriter(out, file)
	}
	// Each advertised size already fits the total budget. Probe one byte past it.
	n, err := io.Copy(out, io.LimitReader(packageReader{ctx, src}, item.size+1))
	if file != nil {
		if closeErr := file.Close(); err == nil {
			err = closeErr
		}
	}
	if err != nil {
		return err
	}
	if n != item.size {
		return fmt.Errorf("content size mismatch")
	}
	return nil
}
