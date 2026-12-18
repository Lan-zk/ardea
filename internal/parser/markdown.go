package parser

import (
	"context"
	"iter"
	"os"
	"strings"

	"github.com/Lan-zk/ardea/internal/model"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	ext "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

type MarkdownParser struct{}

func (MarkdownParser) Name() string { return "markdown" }
func (MarkdownParser) Supports(e string) bool {
	return strings.EqualFold(e, ".md") || strings.EqualFold(e, ".markdown")
}

func (p MarkdownParser) Parse(ctx context.Context, o ParseOptions) (*model.CanonicalDocument, error) {
	src, err := os.ReadFile(o.SourcePath)
	if err != nil {
		return nil, err
	}
	d := document(o, p.Name())
	// Omit Goldmark's HTML transformer, which drops unreferenced definitions.
	md := goldmark.New(goldmark.WithParserOptions(
		parser.WithBlockParsers(util.Prioritized(extension.NewFootnoteBlockParser(), 999)),
		parser.WithInlineParsers(util.Prioritized(extension.NewFootnoteParser(), 101)),
	))
	root := md.Parser().Parse(text.NewReader(src))
	notes := map[int]model.FootnoteRef{}
	// Inline links use indexes assigned in reference order.
	for n := range descendants(root) {
		if f, ok := n.(*ext.Footnote); ok {
			raw, _ := markdownText(f, src, nil)
			note := addBlock(d, model.BlockFootnote, raw, 0, "")
			notes[f.Index] = model.FootnoteRef{Label: string(f.Ref), FootnoteID: note.BlockID}
		}
	}
	err = ast.Walk(root, func(n ast.Node, in bool) (ast.WalkStatus, error) {
		if ctx.Err() != nil {
			return ast.WalkStop, ctx.Err()
		}
		if !in {
			return ast.WalkContinue, nil
		}
		kind, level := model.BlockParagraph, 0
		switch v := n.(type) {
		case *ext.FootnoteList:
			return ast.WalkSkipChildren, nil
		case *ast.Heading:
			kind, level = model.BlockHeading, v.Level
		case *ast.Blockquote:
			kind = model.BlockQuote
		case *ast.FencedCodeBlock:
			var code strings.Builder
			for i := 0; i < v.Lines().Len(); i++ {
				seg := v.Lines().At(i)
				code.Write(seg.Value(src))
			}
			if raw := strings.TrimSpace(code.String()); raw != "" {
				addBlock(d, model.BlockParagraph, raw, 0, "")
			}
			return ast.WalkSkipChildren, nil
		case *ast.CodeBlock:
			var code strings.Builder
			for i := 0; i < v.Lines().Len(); i++ {
				seg := v.Lines().At(i)
				code.Write(seg.Value(src))
			}
			if raw := strings.TrimSpace(code.String()); raw != "" {
				addBlock(d, model.BlockParagraph, raw, 0, "")
			}
			return ast.WalkSkipChildren, nil
		case *ast.Paragraph, *ast.TextBlock:
		default:
			return ast.WalkContinue, nil
		}
		raw, refs := markdownText(n, src, notes)
		if raw != "" {
			addBlock(d, kind, raw, level, "").FootnoteRefs = refs
		}
		return ast.WalkSkipChildren, nil
	})
	if err != nil {
		return nil, err
	}
	return finish(d, o), nil
}

func markdownText(root ast.Node, src []byte, notes map[int]model.FootnoteRef) (string, []model.FootnoteRef) {
	var out strings.Builder
	var refs []model.FootnoteRef
	for n := range descendants(root) {
		switch v := n.(type) {
		case *ast.Paragraph:
			if out.Len() > 0 {
				out.WriteString("\n\n")
			}
		case *ast.Text:
			out.Write(v.Segment.Value(src))
			if v.SoftLineBreak() || v.HardLineBreak() {
				out.WriteByte('\n')
			}
		case *ast.String:
			out.Write(v.Value)
		case *ext.FootnoteLink:
			if ref, ok := notes[v.Index]; ok {
				refs = append(refs, ref)
			}
		}
	}
	return out.String(), refs
}

func descendants(root ast.Node) iter.Seq[ast.Node] {
	return func(yield func(ast.Node) bool) {
		ast.Walk(root, func(n ast.Node, in bool) (ast.WalkStatus, error) {
			if in && n != root && !yield(n) {
				return ast.WalkStop, nil
			}
			return ast.WalkContinue, nil
		})
	}
}
