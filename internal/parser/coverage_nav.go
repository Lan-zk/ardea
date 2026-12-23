package parser

import (
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Lan-zk/ardea/internal/model"
)

var (
	indexPages  = regexp.MustCompile(`^(.+?)[\s,，、.]+([0-9]+(?:[\s,，、]+[0-9]+)*)$`)
	indexSee    = regexp.MustCompile(`(?i)[\s,，。;；]+(?:see also\s+|see\s+|另见|参见)\s*(.+)$`)
	yearPattern = regexp.MustCompile(`\b[12][0-9]{3}\b`)
)

func parseIndexEntry(line string, targets map[string]string) model.IndexEntry {
	e := model.IndexEntry{Resolution: "unresolved"}
	if m := indexSee.FindStringSubmatch(line); m != nil {
		e.SeeAlso = []string{strings.TrimSpace(m[1])}
		line = strings.TrimSuffix(line, m[0])
	}
	e.Term = line
	if m := indexPages.FindStringSubmatch(line); m != nil {
		e.Term = strings.TrimSpace(m[1])
		e.PageLabels = strings.Fields(strings.NewReplacer(",", " ", "，", " ", "、", " ").Replace(m[2]))
	}
	if i := strings.IndexAny(e.Term, ",，"); i >= 0 {
		e.Term, e.Subterm = strings.TrimSpace(e.Term[:i]), strings.TrimSpace(strings.TrimLeft(e.Term[i:], ",，"))
	}
	for _, p := range e.PageLabels {
		if targets[p] == "" {
			e.TargetBlockIDs = nil
			return e
		}
		e.TargetBlockIDs = append(e.TargetBlockIDs, targets[p])
	}
	if len(e.TargetBlockIDs) > 0 {
		e.Resolution = "resolved"
	}
	return e
}

func buildCoverageAndNav(d *model.CanonicalDocument) {
	sections := make(map[string]model.Section, len(d.Sections))
	for _, s := range d.Sections {
		sections[s.SectionID] = s
	}
	d.Coverage = make([]model.BlockCoverageEntry, 0, len(d.Blocks)+len(d.Footnotes))
	d.NavAssets = nil
	targets := map[string]string{}
	register := func(b model.Block, stream string) {
		s, ok := sections[b.SectionID]
		e := model.BlockCoverageEntry{BlockID: b.BlockID, SectionID: b.SectionID, Stream: stream, PageLabel: b.PageLabel, Disposition: "content", Reason: s.Zone}
		switch {
		case !ok || b.BlockID == "" || strings.TrimSpace(b.RawText) == "":
			e.Disposition, e.Reason = "parse_anomaly", "missing section, block id or text"
		case s.Zone == "bibliography" || s.Zone == "index":
			e.Disposition = s.Zone
		case b.Kind == model.BlockHeading || s.Zone == "navigation" || isContents(s.Title):
			e.Disposition, e.Reason = "navigation", "heading or table of contents"
		case s.Zone == "front_paratext" || s.Zone == "back_matter":
			e.Disposition = "paratext"
		}
		d.Coverage = append(d.Coverage, e)
		if b.PageLabel != "" {
			// Even two blocks on one page cannot be disambiguated by a label alone.
			if _, exists := targets[b.PageLabel]; exists || e.Disposition == "index" || e.Disposition == "parse_anomaly" {
				targets[b.PageLabel] = ""
			} else {
				targets[b.PageLabel] = b.BlockID
			}
		}
	}
	for _, b := range d.Blocks {
		register(b, "body")
	}
	for _, b := range d.Footnotes {
		register(b, "footnote")
	}
	for i, b := range d.Blocks {
		zone := d.Coverage[i].Disposition
		if b.Kind == model.BlockHeading || (zone != "index" && zone != "bibliography") {
			continue
		}
		if d.NavAssets == nil {
			d.NavAssets = &model.BookNavAssets{GeneratedAt: time.Now().UTC()}
		}
		nav := d.NavAssets
		if zone == "bibliography" {
			entry := model.BibliographyEntry{BlockID: b.BlockID, RawText: b.RawText, Note: "引用不代表认同，也不代表本书库已收录。"}
			if years := yearPattern.FindAllString(b.RawText, 2); len(years) == 1 {
				entry.ParsedYear, _ = strconv.Atoi(years[0])
			}
			nav.Bibliography = append(nav.Bibliography, entry)
			continue
		}
		for line := range strings.SplitSeq(b.RawText, "\n") {
			if line = strings.TrimSpace(line); line != "" {
				nav.IndexEntries = append(nav.IndexEntries, parseIndexEntry(line, targets))
			}
		}
	}
}

func isContents(title string) bool {
	switch strings.ToLower(strings.TrimSpace(title)) {
	case "目录", "contents", "table of contents":
		return true
	}
	return false
}
