package parser

import (
	"context"
	"os"
	"regexp"
	"strings"

	"github.com/Lan-zk/ardea/internal/model"
)

type TXTParser struct{}

func (TXTParser) Name() string             { return "txt" }
func (TXTParser) Supports(ext string) bool {
	return strings.EqualFold(ext, ".txt") || strings.EqualFold(ext, ".md") || strings.EqualFold(ext, ".markdown")
}

var chapter = regexp.MustCompile(`(?i)^(第[零〇一二三四五六七八九十百千万两0-9０-９ ]+章|chapter\s+\S+)`)

func (p TXTParser) Parse(ctx context.Context, o ParseOptions) (*model.CanonicalDocument, error) {
	data, err := os.ReadFile(o.SourcePath)
	if err != nil {
		return nil, err
	}
	d := document(o, p.Name())
	var lines []string
	flush := func() {
		if len(lines) > 0 {
			for _, chunk := range splitLongTXTBlock(strings.Join(lines, "\n"), 4000) {
				addBlock(d, model.BlockParagraph, chunk, 0, "")
			}
			lines = nil
		}
	}
	for _, line := range strings.Split(strings.TrimPrefix(string(data), "\ufeff"), "\n") {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		line = strings.TrimSuffix(line, "\r")
		trim := strings.TrimSpace(line)
		switch {
		case trim == "":
			flush()
		case chapter.MatchString(trim):
			flush()
			addBlock(d, model.BlockHeading, trim, 1, "")
		default:
			lines = append(lines, line)
		}
	}
	flush()
	return finish(d, o), nil
}

func splitLongTXTBlock(text string, maxRunes int) []string {
	r := []rune(text)
	if len(r) <= maxRunes {
		return []string{text}
	}
	var out []string
	for len(r) > maxRunes {
		cut := maxRunes
		for i := maxRunes - 1; i >= maxRunes/2; i-- {
			switch r[i] {
			case '\n', '。', '！', '？', '.', '!', '?':
				cut = i + 1
				goto emit
			}
		}
	emit:
		if part := strings.TrimSpace(string(r[:cut])); part != "" {
			out = append(out, part)
		}
		r = r[cut:]
	}
	if part := strings.TrimSpace(string(r)); part != "" {
		out = append(out, part)
	}
	return out
}
