package library

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"gopkg.in/yaml.v3"

	"github.com/Lan-zk/ardea/internal/model"
)

// Library represents an opened Ardea library directory on disk.
type Library struct {
	Root      string
	Config    model.LibraryConfig
	WikiRules model.SchemaWikiConfig
	PageTypes map[string]model.PageTypeSchema
	Prompts   map[string]string
	Aliases   model.CurationAliases
	Merges    model.CurationMerges
	Pins      model.CurationPins
}

// InitResult summarizes files and directories initialized by ardea init.
type InitResult struct {
	Root         string   `json:"root"`
	CreatedFiles []string `json:"created_files"`
}

// Init scaffolds a self-contained Ardea library directory with default configs and schemas.
func Init(dir string) (*InitResult, error) {
	if dir == "" {
		dir = "."
	}
	absRoot, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("resolve library path: %w", err)
	}

	dirs := []string{
		absRoot,
		filepath.Join(absRoot, "sources", "sha256"),
		filepath.Join(absRoot, "schema", "page-types"),
		filepath.Join(absRoot, "schema", "prompts"),
		filepath.Join(absRoot, "wiki", "topics"),
		filepath.Join(absRoot, "wiki", "concepts"),
		filepath.Join(absRoot, "wiki", "entities"),
		filepath.Join(absRoot, "wiki", "sources"),
		filepath.Join(absRoot, "wiki", "syntheses"),
		filepath.Join(absRoot, "wiki", "questions"),
		filepath.Join(absRoot, "curation"),
		filepath.Join(absRoot, "build", "doc-ir"),
		filepath.Join(absRoot, "build", "cards"),
		filepath.Join(absRoot, "build", "llm-cache"),
		filepath.Join(absRoot, ".ardea"),
	}
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return nil, fmt.Errorf("create dir %s: %w", d, err)
		}
	}

	var created []string
	err = fs.WalkDir(defaultTemplates, "templates", func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		rel := strings.TrimPrefix(p, "templates/")
		if rel == "gitignore.tmpl" {
			rel = ".gitignore"
		}
		dst := filepath.Join(absRoot, rel)
		if _, statErr := os.Stat(dst); statErr == nil {
			return nil
		}
		data, readErr := defaultTemplates.ReadFile(p)
		if readErr != nil {
			return readErr
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(dst, data, 0o644); err != nil {
			return fmt.Errorf("write %s: %w", dst, err)
		}
		created = append(created, rel)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("populate library templates: %w", err)
	}
	sort.Strings(created)

	return &InitResult{
		Root:         absRoot,
		CreatedFiles: created,
	}, nil
}

// Open loads and validates an existing Ardea library directory.
func Open(dir string) (*Library, error) {
	if dir == "" {
		dir = "."
	}
	absRoot, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("resolve library path: %w", err)
	}
	cfgPath := filepath.Join(absRoot, "ardea.toml")
	if _, err := os.Stat(cfgPath); err != nil {
		return nil, fmt.Errorf("not an ardea library (missing %s): %w", cfgPath, err)
	}

	lib := &Library{
		Root:      absRoot,
		PageTypes: make(map[string]model.PageTypeSchema),
		Prompts:   make(map[string]string),
	}
	if err := lib.Reload(); err != nil {
		return nil, err
	}
	return lib, nil
}

// Reload refreshes configuration, schemas, prompts, and curation files from disk.
func (l *Library) Reload() error {
	cfg, err := LoadConfig(filepath.Join(l.Root, "ardea.toml"))
	if err != nil {
		return err
	}
	l.Config = cfg

	wikiCfg, err := LoadSchemaWiki(filepath.Join(l.Root, "schema", "wiki.toml"))
	if err != nil {
		return err
	}
	l.WikiRules = wikiCfg

	pageTypes, err := LoadPageTypes(filepath.Join(l.Root, "schema", "page-types"))
	if err != nil {
		return err
	}
	l.PageTypes = pageTypes

	prompts, err := LoadPrompts(filepath.Join(l.Root, "schema", "prompts"))
	if err != nil {
		return err
	}
	l.Prompts = prompts

	aliases, merges, pins, err := LoadCuration(filepath.Join(l.Root, "curation"))
	if err != nil {
		return err
	}
	l.Aliases = aliases
	l.Merges = merges
	l.Pins = pins
	return nil
}

const credentialsFileName = ".ardea.credentials.toml"

type credentialsConfig struct {
	LLM struct {
		APIKey string `toml:"api_key"`
	} `toml:"llm"`
	Embedding struct {
		APIKey string `toml:"api_key"`
	} `toml:"embedding"`
}

// LoadConfig reads ardea.toml, overlays .ardea.credentials.toml when present,
// and resolves API keys from environment variables when omitted.
func LoadConfig(path string) (model.LibraryConfig, error) {
	var cfg model.LibraryConfig
	data, err := os.ReadFile(path)
	if err != nil {
		return cfg, fmt.Errorf("read config %s: %w", path, err)
	}
	if err := toml.Unmarshal(data, &cfg); err != nil {
		return cfg, fmt.Errorf("parse config %s: %w", path, err)
	}
	credPath := filepath.Join(filepath.Dir(path), credentialsFileName)
	if credData, err := os.ReadFile(credPath); err == nil {
		var creds credentialsConfig
		if err := toml.Unmarshal(credData, &creds); err != nil {
			return cfg, fmt.Errorf("parse credentials %s: %w", credPath, err)
		}
		if creds.LLM.APIKey != "" {
			cfg.LLM.APIKey = creds.LLM.APIKey
		}
		if creds.Embedding.APIKey != "" {
			cfg.Embedding.APIKey = creds.Embedding.APIKey
		}
	} else if !os.IsNotExist(err) {
		return cfg, fmt.Errorf("read credentials %s: %w", credPath, err)
	}
	if cfg.LLM.APIKey == "" && cfg.LLM.APIKeyEnv != "" {
		cfg.LLM.APIKey = os.Getenv(cfg.LLM.APIKeyEnv)
	}
	if cfg.Embedding.APIKey == "" && cfg.Embedding.APIKeyEnv != "" {
		cfg.Embedding.APIKey = os.Getenv(cfg.Embedding.APIKeyEnv)
	}
	return cfg, nil
}

// LoadSchemaWiki reads schema/wiki.toml.
func LoadSchemaWiki(path string) (model.SchemaWikiConfig, error) {
	var cfg model.SchemaWikiConfig
	data, err := os.ReadFile(path)
	if err != nil {
		return cfg, fmt.Errorf("read wiki schema %s: %w", path, err)
	}
	if err := toml.Unmarshal(data, &cfg); err != nil {
		return cfg, fmt.Errorf("parse wiki schema %s: %w", path, err)
	}
	return cfg, nil
}

// LoadPageTypes reads all *.toml definitions in schema/page-types/.
func LoadPageTypes(dir string) (map[string]model.PageTypeSchema, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read page types %s: %w", dir, err)
	}
	out := make(map[string]model.PageTypeSchema)
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".toml" {
			continue
		}
		p := filepath.Join(dir, entry.Name())
		data, err := os.ReadFile(p)
		if err != nil {
			return nil, fmt.Errorf("read page type %s: %w", p, err)
		}
		var pt model.PageTypeSchema
		if err := toml.Unmarshal(data, &pt); err != nil {
			return nil, fmt.Errorf("parse page type %s: %w", p, err)
		}
		if pt.Type == "" {
			pt.Type = strings.TrimSuffix(entry.Name(), ".toml")
		}
		out[pt.Type] = pt
	}
	return out, nil
}

// LoadPrompts reads all *.md prompt templates in schema/prompts/.
func LoadPrompts(dir string) (map[string]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read prompts %s: %w", dir, err)
	}
	out := make(map[string]string)
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".md" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			return nil, err
		}
		out[entry.Name()] = string(data)
	}
	return out, nil
}

// LoadCuration loads curation/aliases.yaml, merges.yaml, and pins.yaml.
func LoadCuration(dir string) (model.CurationAliases, model.CurationMerges, model.CurationPins, error) {
	var aliases model.CurationAliases
	var merges model.CurationMerges
	var pins model.CurationPins

	if err := readYAMLIfExists(filepath.Join(dir, "aliases.yaml"), &aliases); err != nil {
		return aliases, merges, pins, err
	}
	if aliases.Aliases == nil {
		aliases.Aliases = make(map[string][]string)
	}
	if err := readYAMLIfExists(filepath.Join(dir, "merges.yaml"), &merges); err != nil {
		return aliases, merges, pins, err
	}
	if err := readYAMLIfExists(filepath.Join(dir, "pins.yaml"), &pins); err != nil {
		return aliases, merges, pins, err
	}
	if pins.BookMeta == nil {
		pins.BookMeta = make(map[string]model.BookOverride)
	}
	return aliases, merges, pins, nil
}

func readYAMLIfExists(path string, target any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("read %s: %w", path, err)
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return nil
	}
	if err := yaml.Unmarshal(data, target); err != nil {
		return fmt.Errorf("parse %s: %w", path, err)
	}
	return nil
}

// DefaultIndexTemplate returns the embedded initial wiki/index.md template.
func DefaultIndexTemplate() string {
	data, err := defaultTemplates.ReadFile("templates/wiki/index.md")
	if err != nil {
		return ""
	}
	return string(data)
}

// SQLitePath returns the path to .ardea/meta.sqlite.
func (l *Library) SQLitePath() string {
	return filepath.Join(l.Root, ".ardea", "meta.sqlite")
}

// BlevePath returns the path to .ardea/bleve.
func (l *Library) BlevePath() string {
	return filepath.Join(l.Root, ".ardea", "bleve")
}

// HNSWPath returns the path to .ardea/vectors.hnsw.
func (l *Library) HNSWPath() string {
	return filepath.Join(l.Root, ".ardea", "vectors.hnsw")
}

// WikiDir returns the path to wiki/.
func (l *Library) WikiDir() string {
	return filepath.Join(l.Root, "wiki")
}

// DocIRPath returns the path to build/doc-ir/<bookID>@<revID>.json.
func (l *Library) DocIRPath(bookID, revID string) string {
	return filepath.Join(l.Root, "build", "doc-ir", fmt.Sprintf("%s@%s.json", bookID, revID))
}

// CardsPath returns the path to build/cards/<bookID>.jsonl.
func (l *Library) CardsPath(bookID string) string {
	return filepath.Join(l.Root, "build", "cards", bookID+".jsonl")
}

// LLMCacheDir returns the path to build/llm-cache/.
func (l *Library) LLMCacheDir() string {
	return filepath.Join(l.Root, "build", "llm-cache")
}
