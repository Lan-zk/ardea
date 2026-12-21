package plugins

import (
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"strings"
	"unicode"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/pelletier/go-toml/v2"
)

type PackageManifest struct {
	ManifestVersion int                      `toml:"manifest_version" json:"manifest_version"`
	ProtocolVersion int                      `toml:"protocol_version" json:"protocol_version"`
	ID              string                   `toml:"id" json:"id"`
	Name            string                   `toml:"name" json:"name"`
	Version         string                   `toml:"version" json:"version"`
	Description     string                   `toml:"description" json:"description"`
	Author          string                   `toml:"author" json:"author"`
	Role            string                   `toml:"role" json:"role"`
	Extensions      []string                 `toml:"extensions" json:"extensions"`
	Capabilities    []string                 `toml:"capabilities" json:"capabilities"`
	Processing      string                   `toml:"processing" json:"processing"`
	TimeoutSec      int                      `toml:"timeout_sec" json:"timeout_sec"`
	Settings        []SettingSpec            `toml:"settings" json:"settings,omitempty"`
	Targets         map[string]PackageTarget `toml:"targets" json:"targets"`
}

type PackageTarget struct {
	Entry string `toml:"entry" json:"entry"`
}

func DecodeManifest(r io.Reader) (PackageManifest, error) {
	m := PackageManifest{Processing: "local", TimeoutSec: 1800}
	raw, err := io.ReadAll(io.LimitReader(r, maxManifestBytes+1))
	if err != nil {
		return m, err
	}
	if len(raw) > maxManifestBytes {
		return m, fmt.Errorf("plugin.toml size exceeds limit")
	}
	if err := toml.NewDecoder(bytes.NewReader(raw)).DisallowUnknownFields().Decode(&m); err != nil {
		return m, fmt.Errorf("plugin.toml: %w", err)
	}
	if (m.ManifestVersion != 1 && m.ManifestVersion != 2) || m.ProtocolVersion != 1 || m.Role != "parser" {
		return m, fmt.Errorf("plugin.toml requires manifest_version=1 or 2, protocol_version=1 and role=parser")
	}
	if err := validateID(m.ID); err != nil {
		return m, err
	}
	if strings.TrimSpace(m.Name) == "" || strings.TrimSpace(m.Version) == "" || len(m.Extensions) == 0 || len(m.Targets) == 0 {
		return m, fmt.Errorf("plugin.toml requires name, version, extensions and targets")
	}
	for i, ext := range m.Extensions {
		ext = strings.ToLower(strings.TrimSpace(ext))
		if !strings.HasPrefix(ext, ".") {
			ext = "." + ext
		}
		if ext == "." || strings.ContainsAny(ext, "/\\") || strings.IndexFunc(ext, unicode.IsControl) >= 0 {
			return m, fmt.Errorf("invalid extension %q", ext)
		}
		m.Extensions[i] = ext
	}
	switch m.Processing {
	case "local", "local_service", "remote_service":
	default:
		return m, fmt.Errorf("invalid processing %q", m.Processing)
	}
	if err := validateSettings(m); err != nil {
		return m, fmt.Errorf("plugin.toml: %w", err)
	}
	if len(m.Settings) > 0 {
		if err := checkSettingPresence(raw); err != nil {
			return m, fmt.Errorf("plugin.toml: %w", err)
		}
	}
	if m.TimeoutSec < 10 || m.TimeoutSec > 7200 {
		return m, fmt.Errorf("timeout_sec must be in [10,7200]")
	}
	for key, target := range m.Targets {
		os, arch, _ := strings.Cut(key, "-")
		if os == "" || arch == "" || strings.Contains(arch, "-") {
			return m, fmt.Errorf("invalid target %q, expected os-arch", key)
		}
		if err := validatePackagePath(target.Entry); err != nil {
			return m, err
		}
	}
	return m, nil
}

func MatchTarget(m PackageManifest, goos, goarch string) (PackageTarget, error) {
	key := goos + "-" + goarch
	target, ok := m.Targets[key]
	if !ok {
		return target, fmt.Errorf("missing plugin target %q", key)
	}
	return target, nil
}

func validateID(id string) error {
	if err := library.ValidateParserID(id); err != nil {
		return err
	}
	if len(id) > 64 {
		return fmt.Errorf("plugin ID exceeds 64 characters")
	}
	return validatePackagePath(id)
}

// Apply Windows restrictions even when inspecting a package on Unix.
func validatePackagePath(name string) error {
	if !fs.ValidPath(name) || name == "." || strings.ContainsAny(name, "\\:<>\"|?*") || strings.Contains(name, "${") || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return fmt.Errorf("unsafe plugin path %q", name)
	}
	for part := range strings.SplitSeq(name, "/") {
		base, _, _ := strings.Cut(part, ".")
		base = strings.ToUpper(strings.TrimRight(base, " "))
		if strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") || base == "CON" || base == "PRN" || base == "AUX" || base == "NUL" || base == "CONIN$" || base == "CONOUT$" ||
			((strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) && len([]rune(base)) == 4 && strings.Contains("123456789¹²³", base[3:])) {
			return fmt.Errorf("invalid Windows filename %q", part)
		}
	}
	return nil
}

// Distinguish omitted keys from explicit false and empty values. The public
// schema uses value types so callers need no pointers for ordinary flags.
func checkSettingPresence(raw []byte) error {
	var doc struct {
		Settings []struct {
			Type     string  `toml:"type"`
			Readonly *bool   `toml:"readonly"`
			PathKind *string `toml:"path_kind"`
			Options  []struct {
				Processing *string `toml:"processing"`
			} `toml:"options"`
		} `toml:"settings"`
	}
	if err := toml.Unmarshal(raw, &doc); err != nil {
		return err
	}
	for _, s := range doc.Settings {
		if s.Readonly != nil && s.Type != "url" {
			return fmt.Errorf("readonly requires a URL")
		}
		if s.PathKind != nil && s.Type != "path" {
			return fmt.Errorf("path_kind requires a path")
		}
		for _, o := range s.Options {
			if o.Processing != nil && *o.Processing == "" {
				return fmt.Errorf("empty option processing")
			}
		}
	}
	return nil
}
