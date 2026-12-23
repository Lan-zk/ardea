package model

import "fmt"

// LibraryConfig maps to ardea.toml at the root of a library directory.
type LibraryConfig struct {
	Experiments ExperimentsConfig `toml:"experiments,omitempty" json:"experiments,omitempty"`
	Version     int               `toml:"version" json:"version"`
	Library     LibraryMetaConfig `toml:"library" json:"library"`
	LLM         LLMConfig         `toml:"llm" json:"llm"`
	Embedding   EmbeddingConfig   `toml:"embedding" json:"embedding"`
	Search      SearchConfig      `toml:"search" json:"search"`
	Build       BuildConfig       `toml:"build" json:"build"`
	Parsers     ParsersConfig     `toml:"parsers,omitempty" json:"parsers,omitempty"`

	// Deprecated: preserve legacy entries for migration only. Never authorize
	// automatic execution from library configuration.
	Plugins map[string]PluginEntry `toml:"plugins" json:"plugins"`
}

// ParsersConfig selects parser IDs without granting permission to execute them.
type ParsersConfig struct {
	OCRParser   string            `toml:"ocr_parser,omitempty" json:"ocr_parser,omitempty"`
	OCRFallback string            `toml:"ocr_fallback,omitempty" json:"ocr_fallback,omitempty"` // "off" | "prompt" | "auto"
	ByExt       map[string]string `toml:"by_ext,omitempty" json:"by_ext,omitempty"`
	ByProfile   map[string]string `toml:"by_profile,omitempty" json:"by_profile,omitempty"`
}

// LibraryMetaConfig holds general library settings.
type LibraryMetaConfig struct {
	Name           string `toml:"name" json:"name"`
	OutputLanguage string `toml:"output_language" json:"output_language"`
}

// LLMConfig configures OpenAI-compatible chat/reasoning endpoints.
type LLMConfig struct {
	Provider       string  `toml:"provider" json:"provider"`
	BaseURL        string  `toml:"base_url" json:"base_url"`
	APIKeyEnv      string  `toml:"api_key_env" json:"api_key_env"`
	APIKey         string  `toml:"api_key" json:"api_key"`
	FastModel      string  `toml:"fast_model" json:"fast_model"`
	StrongModel    string  `toml:"strong_model" json:"strong_model"`
	AuditModel     string  `toml:"audit_model" json:"audit_model"`
	Temperature    float64 `toml:"temperature" json:"temperature"`
	MaxConcurrency int     `toml:"max_concurrency" json:"max_concurrency"`
	CacheEnabled   bool    `toml:"cache_enabled" json:"cache_enabled"`
}

// EmbeddingConfig configures vector embedding generation.
type EmbeddingConfig struct {
	Provider         string   `toml:"provider" json:"provider"`
	BaseURL          string   `toml:"base_url" json:"base_url"`
	FallbackBaseURLs []string `toml:"fallback_base_urls,omitempty" json:"fallback_base_urls,omitempty"`
	APIKeyEnv        string   `toml:"api_key_env" json:"api_key_env"`
	APIKey           string   `toml:"api_key" json:"api_key"`
	Model            string   `toml:"model" json:"model"`
	Dimension        int      `toml:"dimension" json:"dimension"`
	BatchSize        int      `toml:"batch_size" json:"batch_size"`
	MaxInputRunes    int      `toml:"max_input_runes,omitempty" json:"max_input_runes,omitempty"`
}

// SearchConfig controls hybrid retrieval defaults.
type SearchConfig struct {
	DefaultMode    string  `toml:"default_mode" json:"default_mode"`
	RRFK           int     `toml:"rrf_k" json:"rrf_k"`
	MaxPerBook     int     `toml:"max_per_book" json:"max_per_book"`
	DefaultWindow  int     `toml:"default_window" json:"default_window"`
	EnableBigram   bool    `toml:"enable_bigram" json:"enable_bigram"`
	SemanticWeight float64 `toml:"semantic_weight" json:"semantic_weight"`
}

// BuildConfig controls ingest and wiki compilation defaults.
type BuildConfig struct {
	DefaultMode         string  `toml:"default_mode" json:"default_mode"`
	DefaultBudget       float64 `toml:"default_budget_usd" json:"default_budget_usd"`
	SectionMinRune      int     `toml:"section_min_runes" json:"section_min_runes"`
	SectionMaxRune      int     `toml:"section_max_runes" json:"section_max_runes"`
	MaxAutoConceptPages int     `toml:"max_auto_concept_pages" json:"max_auto_concept_pages"`
}

// PluginEntry configures an external stdio JSON-RPC parser plugin.
type PluginEntry struct {
	Command    string   `toml:"command" json:"command"`
	Args       []string `toml:"args" json:"args"`
	Extensions []string `toml:"extensions" json:"extensions"`
	TimeoutSec int      `toml:"timeout_sec" json:"timeout_sec"`
}

// SchemaWikiConfig maps to schema/wiki.toml.
type SchemaWikiConfig struct {
	Version              int      `toml:"version" json:"version"`
	RequireAnchorInClaim bool     `toml:"require_anchor_in_claim" json:"require_anchor_in_claim"`
	EpistemicLabels      []string `toml:"epistemic_labels" json:"epistemic_labels"`
	StanceValues         []string `toml:"stance_values" json:"stance_values"`
	MaxCardsPerPage      int      `toml:"max_cards_per_page" json:"max_cards_per_page"`
	PinnedPages          []string `toml:"pinned_pages" json:"pinned_pages"`
}

// PageTypeSchema maps to schema/page-types/<type>.toml.
type PageTypeSchema struct {
	Type        string   `toml:"type" json:"type"`
	Directory   string   `toml:"directory" json:"directory"`
	TitlePrefix string   `toml:"title_prefix" json:"title_prefix"`
	Description string   `toml:"description" json:"description"`
	Sections    []string `toml:"sections" json:"sections"`
	PromptFile  string   `toml:"prompt_file" json:"prompt_file"`
}

// CurationAliases maps to curation/aliases.yaml.
type CurationAliases struct {
	Aliases map[string][]string `yaml:"aliases" json:"aliases"`
}

// ConceptSenseRule defines one sense of an ambiguous concept term.
type ConceptSenseRule struct {
	Slug    string   `yaml:"slug" json:"slug"`
	Context []string `yaml:"context" json:"context"`
}

// ConceptDisambiguateRule splits a homonym concept across different contexts.
type ConceptDisambiguateRule struct {
	Term   string             `yaml:"term" json:"term"`
	Senses []ConceptSenseRule `yaml:"senses" json:"senses"`
}

// CurationMerges maps to curation/merges.yaml.
type CurationMerges struct {
	ForceMerge   [][]string                `yaml:"force_merge" json:"force_merge"`
	DoNotMerge   [][]string                `yaml:"do_not_merge" json:"do_not_merge"`
	Disambiguate []ConceptDisambiguateRule `yaml:"disambiguate,omitempty" json:"disambiguate,omitempty"`
}

// CurationPins maps to curation/pins.yaml.
type CurationPins struct {
	PinnedPages []string                `yaml:"pinned_pages" json:"pinned_pages"`
	HiddenNodes []string                `yaml:"hidden_nodes" json:"hidden_nodes"`
	BookMeta    map[string]BookOverride `yaml:"book_overrides" json:"book_overrides"`
}

// BookOverride allows user metadata overrides in curation/pins.yaml.
type BookOverride struct {
	Title  string `yaml:"title,omitempty" json:"title,omitempty"`
	Author string `yaml:"author,omitempty" json:"author,omitempty"`
	Genre  string `yaml:"genre,omitempty" json:"genre,omitempty"`
}

type ExperimentsConfig struct {
	PassageWindowVectors bool   `toml:"passage_window_vectors" json:"passage_window_vectors"`
	PassagePrefixMode    string `toml:"passage_prefix_mode" json:"passage_prefix_mode"`
	PropositionVectors   bool   `toml:"proposition_vectors" json:"proposition_vectors"`
	SubgraphPPR          bool   `toml:"subgraph_ppr" json:"subgraph_ppr"`
	RerankEnabled        bool   `toml:"rerank_enabled" json:"rerank_enabled"`
}

func (e *ExperimentsConfig) ApplyDefaults() error {
	switch e.PassagePrefixMode {
	case "":
		e.PassagePrefixMode = "none"
	case "none", "deterministic_header", "llm_context":
	default:
		return fmt.Errorf("invalid experiments.passage_prefix_mode %q", e.PassagePrefixMode)
	}
	return nil
}
