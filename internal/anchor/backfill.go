package anchor

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/Lan-zk/ardea/internal/model"
)

var definition = regexp.MustCompile(`(?m)^\[\^a_[\w-]+\]:[^\n]*(?:\n    [^\n]*)*(?:\n|$)`)
var citation = regexp.MustCompile(`\{\{quote:(a_[\w-]+)\}\}|\[\^(a_[\w-]+)\]`)

func BackfillMarkdown(md string, lookup func(string) (*model.Anchor, *model.Book, error)) (string, []string, error) {
	body := definition.ReplaceAllString(md, "")
	quotes := map[string]string{}
	var ids, defs []string
	var out strings.Builder
	last := 0
	for _, m := range citation.FindAllStringSubmatchIndex(body, -1) {
		inline := m[2] >= 0
		group := 4
		if inline {
			group = 2
		}
		id := body[m[group]:m[group+1]]
		if _, ok := quotes[id]; !ok {
			a, b, err := lookup(id)
			if err != nil {
				return "", nil, err
			}
			if a == nil || b == nil {
				return "", nil, fmt.Errorf("unknown citation %s", id)
			}
			quotes[id] = a.Exact
			ids = append(ids, id)
			defs = append(defs, fmt.Sprintf(`[^%s]: 《%s》(%s): "%s"`, id, b.Title, a.PageLabel, strings.ReplaceAll(a.Exact, "\n", "\n    ")))
		}
		out.WriteString(body[last:m[0]])
		if inline {
			fmt.Fprintf(&out, "“%s”", quotes[id])
		}
		fmt.Fprintf(&out, "[^%s]", id)
		last = m[1]
	}
	if len(ids) == 0 {
		return body, nil, nil
	}
	out.WriteString(body[last:])
	return strings.TrimRight(out.String(), "\r\n") + "\n\n" + strings.Join(defs, "\n") + "\n", ids, nil
}
