package library

import (
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/pelletier/go-toml/v2"
	"gopkg.in/yaml.v3"

	"github.com/Lan-zk/ardea/internal/model"
)

var validSchemaTypeRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// CurrentConfigVersion and CurrentWikiSchemaVersion freeze the v0.1.0 config
// format baseline. Older (or missing) versions are accepted; newer versions are
// rejected so an older Ardea build never silently overwrites newer user assets.
const (
	CurrentConfigVersion     = 1
	CurrentWikiSchemaVersion = 1
)

// Library represents an opened Ardea library directory on disk.
type Library struct {
	Root      string
	mu        sync.RWMutex
	Config    model.LibraryConfig
	WikiRules model.SchemaWikiConfig
	PageTypes map[string]model.PageTypeSchema
	Prompts   map[string]string
	Aliases   model.CurationAliases
	Merges    model.CurationMerges
	Pins      model.CurationPins
	Books     model.CurationBooks
	Taxonomy  model.CurationTaxonomy
}

// GetTaxonomy returns a thread-safe cloned snapshot of Library.Taxonomy.
func (l *Library) GetTaxonomy() model.CurationTaxonomy {
	if l == nil {
		return model.CurationTaxonomy{}
	}
	l.mu.RLock()
	defer l.mu.RUnlock()
	out := model.CurationTaxonomy{
		Shelves:   append([]model.ShelfDefinition(nil), l.Taxonomy.Shelves...),
		Relations: append([]model.ConceptRelation(nil), l.Taxonomy.Relations...),
	}
	return out
}

// SetTaxonomy updates Library.Taxonomy under write lock.
func (l *Library) SetTaxonomy(ct model.CurationTaxonomy) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.Taxonomy = ct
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
	wikiCfg, err := LoadSchemaWiki(filepath.Join(l.Root, "schema", "wiki.toml"))
	if err != nil {
		return err
	}
	pageTypes, err := LoadPageTypes(filepath.Join(l.Root, "schema", "page-types"))
	if err != nil {
		return err
	}
	prompts, err := LoadPrompts(filepath.Join(l.Root, "schema", "prompts"))
	if err != nil {
		return err
	}
	aliases, merges, pins, err := LoadCuration(filepath.Join(l.Root, "curation"))
	if err != nil {
		return err
	}
	books, err := LoadCurationBooks(filepath.Join(l.Root, "curation"))
	if err != nil {
		return err
	}
	taxonomy, err := LoadCurationTaxonomy(filepath.Join(l.Root, "curation"))
	if err != nil {
		return err
	}
	l.mu.Lock()
	l.Config = cfg
	l.WikiRules = wikiCfg
	l.PageTypes = pageTypes
	l.Prompts = prompts
	l.Aliases = aliases
	l.Merges = merges
	l.Pins = pins
	l.Books = books
	l.Taxonomy = taxonomy
	l.mu.Unlock()
	return nil
}

const credentialsFileName = ".ardea.credentials.toml"

type credentialsConfig struct {
	LLM struct {
		APIKey string `toml:"api_key"`
	} `toml:"llm"`
}

// LoadDiskConfig reads ardea.toml and overlays .ardea.credentials.toml when
// present. Unlike LoadConfig it never resolves api_key_env from the process
// environment, so writing the result back cannot persist ambient secrets.
func LoadDiskConfig(path string) (model.LibraryConfig, error) {
	var cfg model.LibraryConfig
	data, err := os.ReadFile(path)
	if err != nil {
		return cfg, fmt.Errorf("read config %s: %w", path, err)
	}
	if err := toml.Unmarshal(data, &cfg); err != nil {
		return cfg, fmt.Errorf("parse config %s: %w", path, err)
	}
	if cfg.Version <= 0 {
		cfg.Version = CurrentConfigVersion
	} else if cfg.Version > CurrentConfigVersion {
		return cfg, fmt.Errorf("ardea.toml version %d is newer than this Ardea build (supports up to %d): please upgrade Ardea", cfg.Version, CurrentConfigVersion)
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
	} else if !os.IsNotExist(err) {
		return cfg, fmt.Errorf("read credentials %s: %w", credPath, err)
	}
	return cfg, nil
}

// LoadConfig reads ardea.toml, overlays .ardea.credentials.toml when present,
// and resolves API keys from environment variables when omitted.
func LoadConfig(path string) (model.LibraryConfig, error) {
	cfg, err := LoadDiskConfig(path)
	if err != nil {
		return cfg, err
	}
	if cfg.LLM.APIKey == "" && cfg.LLM.APIKeyEnv != "" {
		cfg.LLM.APIKey = os.Getenv(cfg.LLM.APIKeyEnv)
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
	if cfg.Version <= 0 {
		cfg.Version = CurrentWikiSchemaVersion
	} else if cfg.Version > CurrentWikiSchemaVersion {
		return cfg, fmt.Errorf("schema/wiki.toml version %d is newer than this Ardea build (supports up to %d): please upgrade Ardea", cfg.Version, CurrentWikiSchemaVersion)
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

// LoadPrompts reads all *.md prompt templates in schema/prompts/ and falls back
// to embedded default templates for any newly shipped prompt missing on disk.
// On-disk user customizations always take precedence.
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
	const embeddedDir = "templates/schema/prompts"
	embeddedEntries, err := fs.ReadDir(defaultTemplates, embeddedDir)
	if err == nil {
		for _, entry := range embeddedEntries {
			if entry.IsDir() || filepath.Ext(entry.Name()) != ".md" {
				continue
			}
			if _, exists := out[entry.Name()]; exists {
				continue
			}
			data, readErr := fs.ReadFile(defaultTemplates, path.Join(embeddedDir, entry.Name()))
			if readErr != nil {
				return nil, fmt.Errorf("read embedded prompt %s: %w", entry.Name(), readErr)
			}
			out[entry.Name()] = string(data)
		}
	}
	return out, nil
}

// LoadCurationBooks loads curation/books.yaml; a missing file yields an empty map.
func LoadCurationBooks(dir string) (model.CurationBooks, error) {
	var cb model.CurationBooks
	if err := readYAMLIfExists(filepath.Join(dir, "books.yaml"), &cb); err != nil {
		return cb, err
	}
	if cb.Books == nil {
		cb.Books = make(map[string]model.BookClassification)
	}
	return cb, nil
}

// LoadCurationTaxonomy loads curation/taxonomy.yaml; a missing file yields no shelves.
func LoadCurationTaxonomy(dir string) (model.CurationTaxonomy, error) {
	ct := model.CurationTaxonomy{Shelves: []model.ShelfDefinition{}}
	if err := readYAMLIfExists(filepath.Join(dir, "taxonomy.yaml"), &ct); err != nil {
		return ct, err
	}
	if ct.Shelves == nil {
		ct.Shelves = []model.ShelfDefinition{}
	}
	ct.Relations = normalizeConceptRelations(ct.Relations)
	return ct, nil
}

// SaveCurationBooks normalizes and atomically writes curation/books.yaml.
func SaveCurationBooks(root string, cb model.CurationBooks) error {
	if cb.Books == nil {
		cb.Books = make(map[string]model.BookClassification)
	}
	for id, c := range cb.Books {
		c.Title = strings.TrimSpace(c.Title)
		c.Author = strings.TrimSpace(c.Author)
		c.WorkID = strings.TrimSpace(c.WorkID)
		c.Profile = model.NormalizeProfile(c.Profile)
		c.Tags = model.NormalizeTags(c.Tags)
		c.SuggestedProfile = model.NormalizeProfile(c.SuggestedProfile)
		c.SuggestedTags = model.NormalizeTags(c.SuggestedTags)
		c.ParserHint = strings.TrimSpace(c.ParserHint)
		c.TagSource = strings.TrimSpace(c.TagSource)
		cb.Books[id] = c
	}
	raw, err := yaml.Marshal(cb)
	if err != nil {
		return fmt.Errorf("marshal curation books: %w", err)
	}
	return writeFileAtomic(filepath.Join(root, "curation", "books.yaml"), raw, 0o644)
}

// SaveCurationTaxonomy normalizes and atomically writes curation/taxonomy.yaml.
func SaveCurationTaxonomy(root string, ct model.CurationTaxonomy) error {
	if ct.Shelves == nil {
		ct.Shelves = []model.ShelfDefinition{}
	}
	for i := range ct.Shelves {
		ct.Shelves[i].TagsAll = model.NormalizeTags(ct.Shelves[i].TagsAll)
		ct.Shelves[i].TagsAny = model.NormalizeTags(ct.Shelves[i].TagsAny)
		ct.Shelves[i].ExcludeTags = model.NormalizeTags(ct.Shelves[i].ExcludeTags)
		for j := range ct.Shelves[i].Profiles {
			ct.Shelves[i].Profiles[j] = model.NormalizeProfile(ct.Shelves[i].Profiles[j])
		}
	}
	ct.Relations = normalizeConceptRelations(ct.Relations)
	raw, err := yaml.Marshal(ct)
	if err != nil {
		return fmt.Errorf("marshal curation taxonomy: %w", err)
	}
	return writeFileAtomic(filepath.Join(root, "curation", "taxonomy.yaml"), raw, 0o644)
}

func normalizeConceptRelations(in []model.ConceptRelation) []model.ConceptRelation {
	if len(in) == 0 {
		return nil
	}
	out := make([]model.ConceptRelation, 0, len(in))
	for _, r := range in {
		subj := strings.TrimSpace(r.Subject)
		if subj == "" {
			continue
		}
		out = append(out, model.ConceptRelation{
			Subject:  subj,
			Broader:  model.NormalizeTags(r.Broader),
			Narrower: model.NormalizeTags(r.Narrower),
			Related:  model.NormalizeTags(r.Related),
			Source:   strings.TrimSpace(r.Source),
		})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// Classification returns the effective classification for a book. A recorded
// curation/books.yaml entry wins; otherwise the legacy Genre is mapped into
// Tags, or into Profile when it names a known profile.
func (l *Library) Classification(bookID, legacyGenre string) model.BookClassification {
	if l != nil {
		if c, ok := l.Books.Books[bookID]; ok {
			c.Title = strings.TrimSpace(c.Title)
			c.Author = strings.TrimSpace(c.Author)
			c.WorkID = strings.TrimSpace(c.WorkID)
			c.Profile = model.NormalizeProfile(c.Profile)
			c.Tags = model.NormalizeTags(c.Tags)
			c.SuggestedProfile = model.NormalizeProfile(c.SuggestedProfile)
			c.SuggestedTags = model.NormalizeTags(c.SuggestedTags)
			c.ParserHint = strings.TrimSpace(c.ParserHint)
			c.TagSource = strings.TrimSpace(c.TagSource)
			return c
		}
		if ov, ok := l.Pins.BookMeta[bookID]; ok && strings.TrimSpace(ov.Genre) != "" {
			legacyGenre = ov.Genre
		}
	}
	genre := strings.TrimSpace(legacyGenre)
	if genre == "" {
		return model.BookClassification{}
	}
	if model.IsKnownProfile(genre) {
		return model.BookClassification{Profile: model.NormalizeProfile(genre)}
	}
	return model.BookClassification{Tags: []string{genre}}
}

// ApplyBookClassification overlays c onto b's classification and override fields.
func ApplyBookClassification(b *model.Book, c model.BookClassification) {
	if b == nil {
		return
	}
	if t := strings.TrimSpace(c.Title); t != "" {
		b.Title = t
	}
	if a := strings.TrimSpace(c.Author); a != "" {
		b.Author = a
	}
	b.WorkID = strings.TrimSpace(c.WorkID)
	b.IndexOnly = c.IndexOnly
	b.Profile = c.Profile
	b.Tags = append([]string(nil), c.Tags...)
	b.TagSource = c.TagSource
	b.SuggestedTags = append([]string(nil), c.SuggestedTags...)
	b.SuggestedProfile = c.SuggestedProfile
	b.ParserHint = c.ParserHint
}

// SaveCurationPins normalizes and atomically writes curation/pins.yaml.
func SaveCurationPins(root string, pins model.CurationPins) error {
	pins.PinnedPages = model.NormalizeTags(pins.PinnedPages)
	pins.HiddenNodes = model.NormalizeTags(pins.HiddenNodes)
	if pins.BookMeta == nil {
		pins.BookMeta = make(map[string]model.BookOverride)
	}
	raw, err := yaml.Marshal(pins)
	if err != nil {
		return fmt.Errorf("marshal curation pins: %w", err)
	}
	return writeFileAtomic(filepath.Join(root, "curation", "pins.yaml"), raw, 0o644)
}

// MigrateCuration performs an idempotent one-time migration consolidating:
// 1. legacy curation/pins.yaml book_overrides -> curation/books.yaml
// 2. legacy schema/wiki.toml pinned_pages -> curation/pins.yaml
func MigrateCuration(root string) (bool, error) {
	curationDir := filepath.Join(root, "curation")
	_, _, pins, err := LoadCuration(curationDir)
	if err != nil {
		return false, err
	}
	books, err := LoadCurationBooks(curationDir)
	if err != nil {
		return false, err
	}
	wikiPath := filepath.Join(root, "schema", "wiki.toml")
	wikiCfg, wikiErr := LoadSchemaWiki(wikiPath)
	if wikiErr != nil && !os.IsNotExist(wikiErr) {
		return false, wikiErr
	}

	changedBooks := false
	changedPins := false
	changedWiki := false

	if len(pins.BookMeta) > 0 {
		for bookID, ov := range pins.BookMeta {
			cur, exists := books.Books[bookID]
			if ovTitle := strings.TrimSpace(ov.Title); ovTitle != "" {
				if exists && cur.Title != "" && cur.Title != ovTitle {
					return false, fmt.Errorf("curation migration conflict for %s title: books.yaml=%q vs pins.yaml=%q", bookID, cur.Title, ovTitle)
				}
				cur.Title = ovTitle
			}
			if ovAuthor := strings.TrimSpace(ov.Author); ovAuthor != "" {
				if exists && cur.Author != "" && cur.Author != ovAuthor {
					return false, fmt.Errorf("curation migration conflict for %s author: books.yaml=%q vs pins.yaml=%q", bookID, cur.Author, ovAuthor)
				}
				cur.Author = ovAuthor
			}
			if ovGenre := strings.TrimSpace(ov.Genre); ovGenre != "" {
				if model.IsKnownProfile(ovGenre) {
					normProf := model.NormalizeProfile(ovGenre)
					if exists && cur.Profile != "" && cur.Profile != normProf {
						return false, fmt.Errorf("curation migration conflict for %s profile: books.yaml=%q vs pins.yaml=%q", bookID, cur.Profile, normProf)
					}
					if cur.Profile == "" {
						cur.Profile = normProf
					}
				} else {
					cur.Tags = model.NormalizeTags(append(cur.Tags, ovGenre))
				}
			}
			if cur.TagSource == "" {
				cur.TagSource = model.TagSourceHuman
			}
			books.Books[bookID] = cur
			changedBooks = true
		}
		pins.BookMeta = make(map[string]model.BookOverride)
		changedPins = true
	}

	if wikiErr == nil && len(wikiCfg.PinnedPages) > 0 {
		merged := model.NormalizeTags(append(append([]string(nil), pins.PinnedPages...), wikiCfg.PinnedPages...))
		pins.PinnedPages = merged
		wikiCfg.PinnedPages = nil
		changedPins = true
		changedWiki = true
	}

	if changedBooks {
		if err := SaveCurationBooks(root, books); err != nil {
			return false, err
		}
	}
	if changedPins {
		if err := SaveCurationPins(root, pins); err != nil {
			return false, err
		}
	}
	if changedWiki {
		if err := SaveSchemaWiki(root, wikiCfg); err != nil {
			return false, err
		}
	}
	return changedBooks || changedPins || changedWiki, nil
}

// MergeAISuggestedClassification writes AI suggestions into current while
// preserving human-owned Tags and Profile.
func MergeAISuggestedClassification(current model.BookClassification, tags []string, profile string) model.BookClassification {
	tags = model.NormalizeTags(tags)
	profile = model.NormalizeProfile(profile)
	current.SuggestedTags = tags
	current.SuggestedProfile = profile
	if strings.TrimSpace(current.TagSource) == model.TagSourceHuman {
		return current
	}
	if len(tags) > 0 {
		current.Tags = tags
	}
	if profile != "" {
		current.Profile = profile
	}
	current.TagSource = model.TagSourceAISuggested
	return current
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

// DefaultTemplate reads a default schema/config template relative to internal/library/templates.
func DefaultTemplate(relPath string) ([]byte, error) {
	cleaned := path.Clean(strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(relPath)), "/"))
	if cleaned == "." || strings.HasPrefix(cleaned, "..") {
		return nil, fmt.Errorf("invalid template path %q", relPath)
	}
	return defaultTemplates.ReadFile("templates/" + cleaned)
}

func validateSchemaTypeName(typeName string) (string, error) {
	t := strings.TrimSpace(typeName)
	if !validSchemaTypeRe.MatchString(t) {
		return "", fmt.Errorf("invalid page type %q: expected ^[a-z0-9][a-z0-9_-]*$", typeName)
	}
	return t, nil
}

func writeFileAtomic(dst string, data []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, dst); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// SaveSchemaWiki validates and atomically writes schema/wiki.toml.
func SaveSchemaWiki(root string, cfg model.SchemaWikiConfig) error {
	if cfg.Version <= 0 {
		cfg.Version = 1
	}
	if cfg.MaxCardsPerPage <= 0 {
		cfg.MaxCardsPerPage = 24
	}
	raw, err := toml.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("marshal wiki schema: %w", err)
	}
	return writeFileAtomic(filepath.Join(root, "schema", "wiki.toml"), raw, 0o644)
}

// SaveSchemaWikiRaw parses and atomically writes raw TOML to schema/wiki.toml.
func SaveSchemaWikiRaw(root string, raw []byte) error {
	var cfg model.SchemaWikiConfig
	if err := toml.Unmarshal(raw, &cfg); err != nil {
		return fmt.Errorf("parse wiki schema: %w", err)
	}
	return writeFileAtomic(filepath.Join(root, "schema", "wiki.toml"), raw, 0o644)
}

// SavePageType validates and atomically writes schema/page-types/<type>.toml.
func SavePageType(root string, pt model.PageTypeSchema) error {
	t, err := validateSchemaTypeName(pt.Type)
	if err != nil {
		return err
	}
	pt.Type = t
	if strings.TrimSpace(pt.Directory) == "" {
		pt.Directory = t + "s"
	}
	raw, err := toml.Marshal(pt)
	if err != nil {
		return fmt.Errorf("marshal page type %s: %w", t, err)
	}
	return writeFileAtomic(filepath.Join(root, "schema", "page-types", t+".toml"), raw, 0o644)
}

// SavePageTypeRaw parses and atomically writes raw TOML to schema/page-types/<type>.toml.
func SavePageTypeRaw(root, typeName string, raw []byte) error {
	t, err := validateSchemaTypeName(typeName)
	if err != nil {
		return err
	}
	var pt model.PageTypeSchema
	if err := toml.Unmarshal(raw, &pt); err != nil {
		return fmt.Errorf("parse page type %s: %w", t, err)
	}
	return writeFileAtomic(filepath.Join(root, "schema", "page-types", t+".toml"), raw, 0o644)
}

// DeletePageType deletes schema/page-types/<type>.toml after validating its name.
func DeletePageType(root, typeName string) error {
	t, err := validateSchemaTypeName(typeName)
	if err != nil {
		return err
	}
	p := filepath.Join(root, "schema", "page-types", t+".toml")
	if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// SavePrompt validates the filename and atomically writes schema/prompts/<fileName>.
func SavePrompt(root, fileName, content string) error {
	name := strings.TrimSpace(fileName)
	if name == "" || strings.ContainsAny(name, `/\`) || name == "." || name == ".." || filepath.Ext(name) != ".md" {
		return fmt.Errorf("invalid prompt file name %q", fileName)
	}
	return writeFileAtomic(filepath.Join(root, "schema", "prompts", name), []byte(content), 0o644)
}

// SQLitePath returns the path to .ardea/meta.sqlite.
func (l *Library) SQLitePath() string {
	return filepath.Join(l.Root, ".ardea", "meta.sqlite")
}

// BlevePath returns the path to .ardea/bleve.
func (l *Library) BlevePath() string {
	return filepath.Join(l.Root, ".ardea", "bleve")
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
