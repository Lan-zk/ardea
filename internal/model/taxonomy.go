package model

import "strings"

// Library profiles describing text form and extraction strategy.
const (
	ProfileNonfiction    = "nonfiction"
	ProfileAcademic      = "academic"
	ProfileFiction       = "fiction"
	ProfileReference     = "reference"
	ProfilePrimarySource = "primary_source"
)

const (
	TagSourceHuman       = "human"
	TagSourceAISuggested = "ai_suggested"
)

// IsKnownProfile reports whether s names one of the five library profiles.
func IsKnownProfile(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case ProfileNonfiction, ProfileAcademic, ProfileFiction, ProfileReference, ProfilePrimarySource:
		return true
	}
	return false
}

// NormalizeProfile trims and lowercases a profile name.
func NormalizeProfile(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

// NormalizeTags trims, drops empty tags, and deduplicates while preserving order.
func NormalizeTags(tags []string) []string {
	if len(tags) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(tags))
	out := make([]string, 0, len(tags))
	for _, raw := range tags {
		tag := strings.TrimSpace(raw)
		if tag == "" {
			continue
		}
		if _, ok := seen[tag]; ok {
			continue
		}
		seen[tag] = struct{}{}
		out = append(out, tag)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// Scope is the unified library filter shared by search, query, build, and export.
type Scope struct {
	BookIDs     []string `json:"book_ids,omitempty"`
	TagsAll     []string `json:"tags_all,omitempty"`
	TagsAny     []string `json:"tags_any,omitempty"`
	ExcludeTags []string `json:"exclude_tags,omitempty"`
	Profiles    []string `json:"profiles,omitempty"`
}

// IsEmpty reports whether no constraint is set after trimming.
func (s Scope) IsEmpty() bool {
	n := NormalizeScope(s)
	return len(n.BookIDs) == 0 && len(n.TagsAll) == 0 && len(n.TagsAny) == 0 && len(n.ExcludeTags) == 0 && len(n.Profiles) == 0
}

// NormalizeScope trims and deduplicates every field, dropping blank entries.
func NormalizeScope(s Scope) Scope {
	return Scope{
		BookIDs:     NormalizeTags(s.BookIDs),
		TagsAll:     NormalizeTags(s.TagsAll),
		TagsAny:     NormalizeTags(s.TagsAny),
		ExcludeTags: NormalizeTags(s.ExcludeTags),
		Profiles:    normalizeLower(s.Profiles),
	}
}

func normalizeLower(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, raw := range values {
		v := strings.ToLower(strings.TrimSpace(raw))
		if v == "" {
			continue
		}
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// BookClassification is the persisted human/AI classification for one book.
type BookClassification struct {
	PrimaryLens          string                `yaml:"primary_lens,omitempty" json:"primary_lens,omitempty"`
	SecondaryLenses      []string              `yaml:"secondary_lenses,omitempty" json:"secondary_lenses,omitempty"`
	SectionLensOverrides []SectionLensOverride `yaml:"section_lens_overrides,omitempty" json:"section_lens_overrides,omitempty"`
	Title                string                `yaml:"title,omitempty" json:"title,omitempty"`
	Author               string                `yaml:"author,omitempty" json:"author,omitempty"`
	WorkID               string                `yaml:"work_id,omitempty" json:"work_id,omitempty"`
	IndexOnly            bool                  `yaml:"index_only,omitempty" json:"index_only,omitempty"`
	Profile              string                `yaml:"profile,omitempty" json:"profile,omitempty"`
	Tags                 []string              `yaml:"tags,omitempty" json:"tags,omitempty"`
	ParserHint           string                `yaml:"parser_hint,omitempty" json:"parser_hint,omitempty"`
	TagSource            string                `yaml:"tag_source,omitempty" json:"tag_source,omitempty"`
	SuggestedTags        []string              `yaml:"suggested_tags,omitempty" json:"suggested_tags,omitempty"`
	SuggestedProfile     string                `yaml:"suggested_profile,omitempty" json:"suggested_profile,omitempty"`
}

// CurationBooks maps to curation/books.yaml.
type CurationBooks struct {
	Books map[string]BookClassification `yaml:"books" json:"books"`
}

// ShelfDefinition names a saved combination of Scope filters.
type ShelfDefinition struct {
	ID          string   `yaml:"id" json:"id"`
	Name        string   `yaml:"name" json:"name"`
	TagsAll     []string `yaml:"tags_all,omitempty" json:"tags_all,omitempty"`
	TagsAny     []string `yaml:"tags_any,omitempty" json:"tags_any,omitempty"`
	ExcludeTags []string `yaml:"exclude_tags,omitempty" json:"exclude_tags,omitempty"`
	Profiles    []string `yaml:"profiles,omitempty" json:"profiles,omitempty"`
}

// ConceptRelation records a SKOS-style semantic relation anchored on a concept subject.
type ConceptRelation struct {
	Subject  string   `yaml:"subject" json:"subject"`
	Broader  []string `yaml:"broader,omitempty" json:"broader,omitempty"`
	Narrower []string `yaml:"narrower,omitempty" json:"narrower,omitempty"`
	Related  []string `yaml:"related,omitempty" json:"related,omitempty"`
	Source   string   `yaml:"source,omitempty" json:"source,omitempty"`
}

// CurationTaxonomy maps to curation/taxonomy.yaml.
type CurationTaxonomy struct {
	Shelves   []ShelfDefinition `yaml:"shelves" json:"shelves"`
	Relations []ConceptRelation `yaml:"relations,omitempty" json:"relations,omitempty"`
}

// ExpandNarrowerTerms returns up to maxExtra 1-hop narrower terms from human-confirmed
// SKOS relations whose subject appears in query. Non-human relations (e.g. ai_suggested)
// and transitive (>1-hop) expansions are ignored.
func ExpandNarrowerTerms(relations []ConceptRelation, query string, maxExtra int) []string {
	if len(relations) == 0 || strings.TrimSpace(query) == "" {
		return nil
	}
	if maxExtra <= 0 {
		maxExtra = 8
	}
	lowerQ := strings.ToLower(query)
	seen := map[string]bool{}
	var out []string
	for _, r := range relations {
		src := strings.ToLower(strings.TrimSpace(r.Source))
		if src != "" && src != TagSourceHuman {
			continue
		}
		subj := strings.TrimSpace(r.Subject)
		if subj == "" || !strings.Contains(lowerQ, strings.ToLower(subj)) {
			continue
		}
		for _, n := range r.Narrower {
			n = strings.TrimSpace(n)
			if n == "" {
				continue
			}
			ln := strings.ToLower(n)
			if seen[ln] || strings.Contains(lowerQ, ln) {
				continue
			}
			seen[ln] = true
			out = append(out, n)
			if len(out) >= maxExtra {
				return out
			}
		}
	}
	return out
}
