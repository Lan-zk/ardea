package parser

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/Lan-zk/ardea/internal/model"
)

// ParseOptions configures book parsing and logical sectioning.
type ParseOptions struct {
	BookID          string
	RevisionID      string
	SourcePath      string
	OriginalName    string
	SHA256          string
	ParserHint      string // auto | markdown | txt | epub | pdfium | <plugin>
	SectionMinRunes int
	SectionMaxRunes int
	TitleOverride   string
	AuthorOverride  string
	GenreOverride   string
	ProgressFn      func(percent int, msg string)
}

// Parser converts a source file into Canonical Document IR.
type Parser interface {
	Name() string
	Supports(ext string) bool
	Parse(ctx context.Context, opts ParseOptions) (*model.CanonicalDocument, error)
}

// Registry routes source files to built-in or external stdio parsers.
type Registry struct {
	parsers map[string]Parser
	order   []string
}

// NewRegistry creates an empty parser registry.
func NewRegistry() *Registry {
	return &Registry{
		parsers: make(map[string]Parser),
	}
}

// Register adds a parser under its Name().
func (r *Registry) Register(p Parser) {
	name := p.Name()
	if _, exists := r.parsers[name]; !exists {
		r.order = append(r.order, name)
	}
	r.parsers[name] = p
}

// Resolve selects an explicit parser by hint or picks the first registered parser supporting ext.
func (r *Registry) Resolve(ext, hint string) (Parser, error) {
	ext = strings.ToLower(strings.TrimSpace(ext))
	hint = strings.ToLower(strings.TrimSpace(hint))
	if hint != "" && hint != "auto" {
		p, ok := r.parsers[hint]
		if !ok {
			return nil, fmt.Errorf("parser %q not registered", hint)
		}
		return p, nil
	}
	for _, name := range r.order {
		p := r.parsers[name]
		if p.Supports(ext) {
			return p, nil
		}
	}
	return nil, fmt.Errorf("no parser supports extension %q", ext)
}

// Parse routes opts.SourcePath to the resolved parser.
func (r *Registry) Parse(ctx context.Context, opts ParseOptions) (*model.CanonicalDocument, error) {
	ext := filepath.Ext(opts.SourcePath)
	p, err := r.Resolve(ext, opts.ParserHint)
	if err != nil {
		return nil, err
	}
	return p.Parse(ctx, opts)
}
