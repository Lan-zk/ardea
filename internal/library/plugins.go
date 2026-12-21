package library

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// MachineParserEntry grants local execution permission for one parser.
type MachineParserEntry struct {
	ConfigStatus        string   `toml:"config_status,omitempty" json:"config_status,omitempty"`
	ActiveEndpoints     []string `toml:"active_endpoints,omitempty" json:"active_endpoints,omitempty"`
	EffectiveProcessing string   `toml:"effective_processing,omitempty" json:"effective_processing,omitempty"`
	ConfigTrustDigest   string   `toml:"config_trust_digest,omitempty" json:"config_trust_digest,omitempty"`
	ConfigRev           int      `toml:"config_rev,omitempty" json:"config_rev,omitempty"`
	HasSettings         bool     `toml:"has_settings,omitempty" json:"has_settings,omitempty"`
	Source              string   `toml:"source,omitempty" json:"source,omitempty"`
	Name                string   `toml:"name,omitempty" json:"name,omitempty"`
	Description         string   `toml:"description,omitempty" json:"description,omitempty"`
	Version             string   `toml:"version,omitempty" json:"version,omitempty"`
	Processing          string   `toml:"processing,omitempty" json:"processing,omitempty"`
	Instance            string   `toml:"instance,omitempty" json:"instance,omitempty"`
	Digest              string   `toml:"digest,omitempty" json:"digest,omitempty"`
	Entry               string   `toml:"entry,omitempty" json:"entry,omitempty"`
	Command             string   `toml:"command,omitempty" json:"command,omitempty"`
	Enabled             *bool    `toml:"enabled,omitempty" json:"enabled,omitempty"`
	Args                []string `toml:"args,omitempty" json:"args,omitempty"`
	Extensions          []string `toml:"extensions" json:"extensions"`
	Capabilities        []string `toml:"capabilities,omitempty" json:"capabilities,omitempty"`
	AllowAuto           bool     `toml:"allow_auto,omitempty" json:"allow_auto,omitempty"`
	TimeoutSec          int      `toml:"timeout_sec,omitempty" json:"timeout_sec,omitempty"`
	EnvPass             []string `toml:"env_pass,omitempty" json:"env_pass,omitempty"`
}

func (e MachineParserEntry) IsEnabled() bool { return e.Enabled == nil || *e.Enabled }

type AutoGrant struct {
	ConfigTrustDigest string `toml:"config_trust_digest,omitempty" json:"config_trust_digest,omitempty"`
	Scope             string `toml:"scope,omitempty" json:"scope,omitempty"`
	LibraryPath       string `toml:"library_path" json:"library_path"`
	LibraryIdentity   string `toml:"library_identity" json:"library_identity"`
	PluginID          string `toml:"plugin_id" json:"plugin_id"`
	Digest            string `toml:"digest" json:"digest"`
	Purpose           string `toml:"purpose" json:"purpose"`
}

type MachinePluginsConfig struct {
	SchemaVersion int                           `toml:"schema_version,omitempty" json:"schema_version,omitempty"`
	AutoGrants    []AutoGrant                   `toml:"auto_grants,omitempty" json:"auto_grants,omitempty"`
	Parsers       map[string]MachineParserEntry `toml:"parsers" json:"parsers"`
}

func DefaultPluginsConfigPath() (string, error) {
	if path := os.Getenv("ARDEA_PLUGINS_CONFIG"); path != "" {
		return path, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "ardea", "plugins.toml"), nil
}

var parserIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

func ValidateParserID(id string) error {
	if !parserIDPattern.MatchString(id) {
		return fmt.Errorf("invalid parser ID %q: expected %s", id, parserIDPattern)
	}
	switch id {
	case "auto", "markdown", "txt", "epub", "pdfium":
		return fmt.Errorf("parser ID %q is reserved for built-ins", id)
	}
	return nil
}

func (cfg MachinePluginsConfig) validate() error {
	if cfg.SchemaVersion < 0 || cfg.SchemaVersion > 2 {
		return fmt.Errorf("unsupported plugins schema version %d", cfg.SchemaVersion)
	}
	for id, entry := range cfg.Parsers {
		switch entry.ConfigStatus {
		case "", "ready", "not_applicable", "incomplete", "invalid":
		default:
			return fmt.Errorf("invalid config status for %q", id)
		}
		switch entry.EffectiveProcessing {
		case "", "local", "local_service", "remote_service":
		default:
			return fmt.Errorf("invalid effective processing for %q", id)
		}
		if entry.ConfigRev < 0 {
			return fmt.Errorf("negative config revision for %q", id)
		}
		if err := ValidateParserID(id); err != nil {
			return err
		}
		switch entry.Source {
		case "", "manual":
			if strings.TrimSpace(entry.Command) == "" || entry.Instance != "" || entry.Entry != "" {
				return fmt.Errorf("manual parser %q requires command and forbids instance and entry", id)
			}
		case "managed":
			if !safePluginPath(entry.Instance) || strings.Contains(entry.Instance, "/") || strings.TrimSpace(entry.Digest) == "" || !safePluginPath(entry.Entry) {
				return fmt.Errorf("managed parser %q requires safe instance, digest and relative entry", id)
			}
			if entry.Command != "" || entry.Args != nil || entry.EnvPass != nil {
				return fmt.Errorf("managed parser %q forbids command, args and env_pass", id)
			}
		default:
			return fmt.Errorf("invalid parser source %q for %q", entry.Source, id)
		}
		switch entry.Processing {
		case "", "local", "local_service", "remote_service":
		default:
			return fmt.Errorf("invalid processing %q for %q", entry.Processing, id)
		}
	}
	for _, g := range cfg.AutoGrants {
		if err := g.validate(); err != nil {
			return err
		}
	}
	return nil
}

func safePluginPath(path string) bool {
	return strings.TrimSpace(path) != "" && path != "." && fs.ValidPath(path) && filepath.IsLocal(path) && !strings.ContainsAny(path, "\\:\x00")
}

func (g AutoGrant) validate() error {
	if strings.TrimSpace(g.LibraryPath) == "" || strings.TrimSpace(g.LibraryIdentity) == "" || strings.TrimSpace(g.Digest) == "" {
		return fmt.Errorf("incomplete auto grant for %q", g.PluginID)
	}
	switch g.Purpose {
	case "ocr_fallback", "by_extension", "by_profile", "book_hint":
		return ValidateParserID(g.PluginID)
	default:
		return fmt.Errorf("invalid auto grant purpose %q", g.Purpose)
	}
}

func LoadMachinePlugins(path string) (MachinePluginsConfig, error) {
	cfg := MachinePluginsConfig{Parsers: make(map[string]MachineParserEntry)}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return cfg, nil
	}
	if err != nil {
		return MachinePluginsConfig{}, err
	}
	if err := toml.NewDecoder(bytes.NewReader(data)).DisallowUnknownFields().Decode(&cfg); err != nil {
		return MachinePluginsConfig{}, fmt.Errorf("parse %s: %w", path, err)
	}
	if err := cfg.validate(); err != nil {
		return MachinePluginsConfig{}, fmt.Errorf("%s: %w", path, err)
	}
	return cfg, nil
}

func SaveMachinePlugins(path string, cfg MachinePluginsConfig) error {
	if err := cfg.validate(); err != nil {
		return err
	}
	if def, err := DefaultPluginsConfigPath(); err == nil && filepath.Clean(path) == filepath.Clean(def) {
		store, err := DefaultPluginsStoreDir()
		if err != nil {
			return err
		}
		if err := BindPluginsStore(path, store); err != nil {
			return err
		}
	}
	if cfg.SchemaVersion == 2 {
		old, err := os.ReadFile(path)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if err == nil {
			var header struct {
				SchemaVersion int `toml:"schema_version"`
			}
			if err := toml.Unmarshal(old, &header); err != nil {
				return err
			}
			if header.SchemaVersion < 2 {
				if err := createOnce(path+".v1.bak", old); err != nil {
					return err
				}
			}
		}
	}
	data, err := toml.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("marshal %s: %w", path, err)
	}
	return writeFileAtomic(path, data, 0o600)
}

func DefaultPluginsStoreDir() (string, error) {
	if dir := os.Getenv("ARDEA_PLUGINS_DIR"); dir != "" {
		return dir, nil
	}
	if path := os.Getenv("ARDEA_PLUGINS_CONFIG"); path != "" {
		return filepath.Join(filepath.Dir(path), "plugins-store"), nil
	}
	if runtime.GOOS == "windows" {
		dir, err := os.UserCacheDir()
		if err != nil {
			dir, err = os.UserConfigDir()
		}
		if err != nil {
			return "", err
		}
		return filepath.Join(dir, "Ardea", "plugins"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "share", "ardea", "plugins"), nil
}

func DefaultPluginsLockPath() (string, error) {
	path, err := DefaultPluginsConfigPath()
	if err != nil {
		return "", err
	}
	return pluginsLockPath(path), nil
}

func pluginsLockPath(path string) string { return filepath.Join(filepath.Dir(path), "plugins.lock") }

func DirectoryIdentity(dir string) (canonical string, identity string, err error) {
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", "", err
	}
	abs, err := filepath.Abs(resolved)
	if err != nil {
		return "", "", err
	}
	canonical = filepath.Clean(abs)
	identity, err = directoryID(canonical)
	return canonical, identity, err
}

func ManualParserDigest(entry MachineParserEntry) string {
	data := entry.Command + "\x00" + strings.Join(entry.Args, "\x00")
	return fmt.Sprintf("manual:%x", sha256.Sum256([]byte(data)))
}

func EffectiveDigest(entry MachineParserEntry) string {
	if entry.Source == "managed" {
		return entry.Digest
	}
	return ManualParserDigest(entry)
}

func autoGrant(cfg MachinePluginsConfig, libraryDir, pluginID, purpose, scope string) (AutoGrant, error) {
	entry, ok := cfg.Parsers[pluginID]
	if !ok {
		return AutoGrant{}, fmt.Errorf("parser %q not registered", pluginID)
	}
	path, id, err := DirectoryIdentity(libraryDir)
	if err != nil {
		return AutoGrant{}, err
	}
	mode := entry.EffectiveProcessing
	if mode == "" {
		mode = entry.Processing
	}
	if scope == "" && (entry.ConfigTrustDigest != "" || entry.HasSettings || (mode != "" && mode != "local")) {
		return AutoGrant{}, fmt.Errorf("explicit scope required")
	}
	if scope != "" {
		if strings.TrimSpace(scope) != scope || (purpose == "ocr_fallback" && scope != ".pdf") || (purpose == "by_extension" && (!strings.HasPrefix(scope, ".") || len(scope) < 2 || strings.ContainsAny(scope, "/\\*"))) {
			return AutoGrant{}, fmt.Errorf("invalid grant scope")
		}
	}
	if mode == "remote_service" && (len(entry.ActiveEndpoints) == 0 || entry.ConfigTrustDigest == "") {
		return AutoGrant{}, fmt.Errorf("remote parser requires configured endpoints")
	}
	g := AutoGrant{Scope: scope, ConfigTrustDigest: entry.ConfigTrustDigest, LibraryPath: path, LibraryIdentity: id, PluginID: pluginID, Digest: EffectiveDigest(entry), Purpose: purpose}
	return g, g.validate()
}

func GrantAuto(cfg *MachinePluginsConfig, libraryDir, pluginID, purpose string) error {
	return GrantAutoScoped(cfg, libraryDir, pluginID, purpose, "")
}

func GrantAutoScoped(cfg *MachinePluginsConfig, libraryDir, pluginID, purpose, scope string) error {
	g, err := autoGrant(*cfg, libraryDir, pluginID, purpose, scope)
	if err != nil {
		return err
	}
	if scope != "" {
		cfg.SchemaVersion = 2
	}
	if !slices.Contains(cfg.AutoGrants, g) {
		cfg.AutoGrants = append(cfg.AutoGrants, g)
	}
	return nil
}

func HasValidAutoGrant(cfg MachinePluginsConfig, libraryDir, pluginID, purpose string) bool {
	return HasValidAutoGrantScoped(cfg, libraryDir, pluginID, purpose, "")
}

func HasValidAutoGrantScoped(cfg MachinePluginsConfig, libraryDir, pluginID, purpose, scope string) bool {
	entry := cfg.Parsers[pluginID]
	if !entry.IsEnabled() || !entry.AllowAuto {
		return false
	}
	switch entry.ConfigStatus {
	case "", "not_applicable", "ready":
	default:
		return false
	}
	g, err := autoGrant(cfg, libraryDir, pluginID, purpose, scope)
	if err != nil {
		return false
	}
	if slices.Contains(cfg.AutoGrants, g) {
		return true
	}
	// Legacy grants were purpose-wide and only apply to unconfigured local parsers.
	legacy, err := autoGrant(cfg, libraryDir, pluginID, purpose, "")
	return err == nil && slices.Contains(cfg.AutoGrants, legacy)
}

func RevokeAutoGrantsForPlugin(cfg *MachinePluginsConfig, pluginID string) {
	cfg.AutoGrants = slices.DeleteFunc(cfg.AutoGrants, func(g AutoGrant) bool { return g.PluginID == pluginID })
}

func RevokeAutoGrantsForStaleDigest(cfg *MachinePluginsConfig, pluginID, currentDigest string) {
	cfg.AutoGrants = slices.DeleteFunc(cfg.AutoGrants, func(g AutoGrant) bool { return g.PluginID == pluginID && g.Digest != currentDigest })
}

func UpdateMachinePlugins(ctx context.Context, path string, mutate func(*MachinePluginsConfig) error) error {
	release, err := AcquireLockPath(ctx, pluginsLockPath(path))
	if err != nil {
		return err
	}
	defer release()
	cfg, err := LoadMachinePlugins(path)
	if err != nil {
		return err
	}
	if err := mutate(&cfg); err != nil {
		return err
	}
	return SaveMachinePlugins(path, cfg)
}

// Publish a complete immutable file even when different registry locks race.
func createOnce(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".publish-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err = os.Link(f.Name(), path); os.IsExist(err) {
		return nil
	}
	return err
}

func BindPluginsStore(path, store string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return err
	}
	canonical, err := filepath.Abs(filepath.Join(parent, filepath.Base(path)))
	if err != nil {
		return err
	}
	if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
		return fmt.Errorf("unsafe plugin registry")
	}
	if err := os.MkdirAll(store, 0700); err != nil {
		return err
	}
	if info, err := os.Lstat(store); err != nil || !info.IsDir() {
		return fmt.Errorf("unsafe plugin store")
	}
	marker := filepath.Join(store, ".registry-binding")
	if _, err := os.Lstat(marker); os.IsNotExist(err) {
		if err := createOnce(marker, []byte(canonical)); err != nil {
			return err
		}
	}
	if info, err := os.Lstat(marker); err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("unsafe registry binding")
	}
	b, err := os.ReadFile(marker)
	if err != nil {
		return err
	}
	if string(b) != canonical {
		return fmt.Errorf("plugin store already bound to a different registry (.registry-binding)")
	}
	return nil
}
