package configimport

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"

	"github.com/Lan-zk/ardea/internal/model"
)

// MagpieSource represents a single usable LLM endpoint discovered from ~/.config/magpie.
type MagpieSource struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Kind          string   `json:"kind"` // gateway | provider
	BaseURL       string   `json:"base_url"`
	APIKey        string   `json:"-"`
	HasKey        bool     `json:"has_key"`
	Models        []string `json:"models,omitempty"`
	DefaultFast   string   `json:"default_fast,omitempty"`
	DefaultStrong string   `json:"default_strong,omitempty"`
	Available     bool     `json:"available"`
}

// MagpieSnapshot summarizes all usable endpoints discovered in Magpie's config directory.
type MagpieSnapshot struct {
	ConfigDir   string         `json:"config_dir"`
	GatewayAddr string         `json:"gateway_addr,omitempty"`
	Sources     []MagpieSource `json:"sources"`
}

// DefaultMagpieDir returns ~/.config/magpie.
func DefaultMagpieDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "magpie"), nil
}

// DiscoverMagpie reads Magpie's local gateway and provider configs without logging secrets.
func DiscoverMagpie(configDir string) (*MagpieSnapshot, error) {
	if strings.TrimSpace(configDir) == "" {
		d, err := DefaultMagpieDir()
		if err != nil {
			return nil, err
		}
		configDir = d
	}
	if _, err := os.Stat(configDir); err != nil {
		return nil, fmt.Errorf("magpie config dir not found (%s): %w", configDir, err)
	}

	snap := &MagpieSnapshot{ConfigDir: configDir}

	if gw, ok := discoverGateway(configDir); ok {
		snap.GatewayAddr = strings.TrimSuffix(strings.TrimPrefix(gw.BaseURL, "http://"), "/v1")
		snap.Sources = append(snap.Sources, gw)
	}

	provs := discoverProviders(configDir)
	snap.Sources = append(snap.Sources, provs...)

	return snap, nil
}

func discoverGateway(dir string) (MagpieSource, bool) {
	raw, err := os.ReadFile(filepath.Join(dir, "gateway.json"))
	if err != nil {
		return MagpieSource{}, false
	}
	var gw struct {
		Addr    string `json:"addr"`
		Version string `json:"version"`
	}
	if err := json.Unmarshal(raw, &gw); err != nil || strings.TrimSpace(gw.Addr) == "" {
		return MagpieSource{}, false
	}

	key := readGatewayKey(dir)
	baseURL := "http://" + strings.TrimSuffix(strings.TrimSpace(gw.Addr), "/") + "/v1"

	models, online := probeModels(baseURL, key)
	fast, strong := pickDefaultModels(models)
	if fast == "" {
		fast = "auto/deepseek-flash"
	}
	if strong == "" {
		strong = "auto/deepseek-v4-pro"
	}

	name := "Magpie Local Gateway"
	if gw.Version != "" {
		name += " (v" + gw.Version + ")"
	}
	return MagpieSource{
		ID:            "gateway",
		Name:          name,
		Kind:          "gateway",
		BaseURL:       baseURL,
		APIKey:        key,
		HasKey:        key != "",
		Models:        models,
		DefaultFast:   fast,
		DefaultStrong: strong,
		Available:     online,
	}, true
}

func readGatewayKey(dir string) string {
	if raw, err := os.ReadFile(filepath.Join(dir, "caller-keys.json")); err == nil {
		var keys []struct {
			Secret string `json:"secret"`
		}
		if json.Unmarshal(raw, &keys) == nil {
			for _, k := range keys {
				if strings.TrimSpace(k.Secret) != "" {
					return strings.TrimSpace(k.Secret)
				}
			}
		}
	}
	if raw, err := os.ReadFile(filepath.Join(dir, "settings.json")); err == nil {
		var st struct {
			LanKey string `json:"lanKey"`
		}
		if json.Unmarshal(raw, &st) == nil && strings.TrimSpace(st.LanKey) != "" {
			return strings.TrimSpace(st.LanKey)
		}
	}
	return ""
}

func probeModels(baseURL, key string) ([]string, bool) {
	client := &http.Client{Timeout: 2 * time.Second}
	req, err := http.NewRequest(http.MethodGet, strings.TrimRight(baseURL, "/")+"/models", nil)
	if err != nil {
		return nil, false
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, false
	}
	var payload struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, true
	}
	out := make([]string, 0, len(payload.Data))
	for _, m := range payload.Data {
		if id := strings.TrimSpace(m.ID); id != "" {
			out = append(out, id)
		}
	}
	return out, true
}

func discoverProviders(dir string) []MagpieSource {
	raw, err := os.ReadFile(filepath.Join(dir, "providers.json"))
	if err != nil {
		return nil
	}
	var doc struct {
		Providers []struct {
			ID     string   `json:"id"`
			Name   string   `json:"name"`
			Chat   string   `json:"chat"`
			Key    string   `json:"key"`
			Keys   []any    `json:"keys"`
			Models []string `json:"models"`
		} `json:"providers"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil
	}

	var out []MagpieSource
	for _, p := range doc.Providers {
		chatURL := strings.TrimSpace(p.Chat)
		if chatURL == "" {
			continue
		}
		key := extractProviderKey(p.Key, p.Keys)
		if key == "" {
			continue
		}
		name := strings.TrimSpace(p.Name)
		if name == "" {
			name = p.ID
		}
		fast, strong := pickDefaultModels(p.Models)
		out = append(out, MagpieSource{
			ID:            p.ID,
			Name:          name,
			Kind:          "provider",
			BaseURL:       strings.TrimRight(chatURL, "/"),
			APIKey:        key,
			HasKey:        true,
			Models:        p.Models,
			DefaultFast:   fast,
			DefaultStrong: strong,
			Available:     true,
		})
	}
	return out
}

func extractProviderKey(direct string, keys []any) string {
	if strings.TrimSpace(direct) != "" {
		return strings.TrimSpace(direct)
	}
	for _, item := range keys {
		switch v := item.(type) {
		case string:
			if strings.TrimSpace(v) != "" {
				return strings.TrimSpace(v)
			}
		case map[string]any:
			if off, ok := v["off"].(bool); ok && off {
				continue
			}
			if k, ok := v["key"].(string); ok && strings.TrimSpace(k) != "" {
				return strings.TrimSpace(k)
			}
		}
	}
	return ""
}

func pickDefaultModels(models []string) (fast, strong string) {
	for _, m := range models {
		low := strings.ToLower(m)
		if strings.Contains(low, "deepseek") && strings.Contains(low, "flash") {
			fast = m
			break
		}
	}
	for _, m := range models {
		low := strings.ToLower(m)
		if fast == "" && (strings.Contains(low, "flash") || strings.Contains(low, "mini") || strings.Contains(low, "haiku") || strings.Contains(low, "fast")) {
			fast = m
		}
		if strong == "" && (strings.Contains(low, "pro") || strings.Contains(low, "sonnet") || strings.Contains(low, "5.4") || strings.Contains(low, "5.3") || strings.Contains(low, "opus")) {
			strong = m
		}
	}
	if fast == "" && len(models) > 0 {
		fast = models[0]
	}
	if strong == "" {
		strong = fast
	}
	return fast, strong
}

// FindSource locates a source by ID (empty ID prefers gateway, then first available).
func (s *MagpieSnapshot) FindSource(id string) (MagpieSource, error) {
	if s == nil || len(s.Sources) == 0 {
		return MagpieSource{}, errors.New("no usable Magpie model sources found")
	}
	if strings.TrimSpace(id) == "" {
		for _, src := range s.Sources {
			if src.ID == "gateway" && src.Available {
				return src, nil
			}
		}
		return s.Sources[0], nil
	}
	for _, src := range s.Sources {
		if strings.EqualFold(src.ID, id) {
			return src, nil
		}
	}
	return MagpieSource{}, fmt.Errorf("magpie source %q not found", id)
}

// ApplyMagpieSource writes the selected Magpie source into cfg, configuring local embeddings
// when no dedicated embedding endpoint is configured.
func ApplyMagpieSource(cfg *model.LibraryConfig, src MagpieSource, fastModel, strongModel string) {
	if strings.TrimSpace(fastModel) == "" {
		fastModel = src.DefaultFast
	}
	if strings.TrimSpace(strongModel) == "" {
		strongModel = src.DefaultStrong
	}
	if strings.TrimSpace(strongModel) == "" {
		strongModel = fastModel
	}

	cfg.LLM.Provider = "openai-compatible"
	cfg.LLM.BaseURL = src.BaseURL
	cfg.LLM.APIKey = src.APIKey
	cfg.LLM.APIKeyEnv = ""
	if fastModel != "" {
		cfg.LLM.FastModel = fastModel
	}
	if strongModel != "" {
		cfg.LLM.StrongModel = strongModel
	}

	// Magpie chat gateways rarely expose OpenAI embeddings; fall back cleanly to local embeddings
	// unless the user already configured an embedding key.
	if cfg.Embedding.APIKey == "" && (cfg.Embedding.Provider == "" || cfg.Embedding.Provider == "openai-compatible" || cfg.Embedding.Provider == "local") {
		cfg.Embedding.Provider = "local"
		cfg.Embedding.BaseURL = ""
		cfg.Embedding.APIKey = ""
		cfg.Embedding.APIKeyEnv = ""
		cfg.Embedding.Model = "ardea-local-hash-v1"
		cfg.Embedding.Dimension = 256
	}
}

const credentialsFileName = ".ardea.credentials.toml"

type credentialsTOML struct {
	LLM struct {
		APIKey string `toml:"api_key,omitempty"`
	} `toml:"llm"`
	Embedding struct {
		APIKey string `toml:"api_key,omitempty"`
	} `toml:"embedding"`
}

// SaveConfigAtomic persists ardea.toml (0o644) without secrets and splits any
// API keys into .ardea.credentials.toml (0o600).
func SaveConfigAtomic(libRoot string, cfg model.LibraryConfig) error {
	var creds credentialsTOML
	creds.LLM.APIKey = cfg.LLM.APIKey
	creds.Embedding.APIKey = cfg.Embedding.APIKey
	cfg.LLM.APIKey = ""
	cfg.Embedding.APIKey = ""

	data, err := toml.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("marshal ardea.toml: %w", err)
	}
	cfgPath := filepath.Join(libRoot, "ardea.toml")
	prevCfg, prevErr := os.ReadFile(cfgPath)
	if err := writeFileAtomic(libRoot, "ardea.toml", data, 0o644); err != nil {
		return err
	}

	credPath := filepath.Join(libRoot, credentialsFileName)
	var credErr error
	if creds.LLM.APIKey == "" && creds.Embedding.APIKey == "" {
		if err := os.Remove(credPath); err != nil && !os.IsNotExist(err) {
			credErr = err
		}
	} else {
		credData, err := toml.Marshal(creds)
		if err != nil {
			credErr = fmt.Errorf("marshal credentials: %w", err)
		} else {
			credErr = writeFileAtomic(libRoot, credentialsFileName, credData, 0o600)
		}
	}
	if credErr != nil {
		if prevErr == nil {
			_ = writeFileAtomic(libRoot, "ardea.toml", prevCfg, 0o644)
		}
		return credErr
	}
	return nil
}

func writeFileAtomic(dir, name string, data []byte, perm os.FileMode) error {
	f, err := os.CreateTemp(dir, "."+name+".*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)

	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp, perm); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, name))
}

// RedactKey masks an API key for safe display in CLI/UI/API responses.
func RedactKey(key string) string {
	k := strings.TrimSpace(key)
	if k == "" {
		return ""
	}
	if len(k) <= 6 {
		return "***"
	}
	return "***" + k[len(k)-4:]
}
