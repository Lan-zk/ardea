package library

import (
	"strings"

	"github.com/Lan-zk/ardea/internal/model"
)

// SuggestBookProfile estimates the reading profile from genre and document structure.
func SuggestBookProfile(doc *model.CanonicalDocument) string {
	genre := strings.ToLower(strings.TrimSpace(doc.Book.Genre + " " + doc.Book.Profile))
	// A prior nonfiction suggestion must not count as a fiction keyword.
	genre = strings.ReplaceAll(genre, model.ProfileNonfiction, "")
	scores := map[string]int{}
	hasGenre := func(words ...string) bool {
		for _, w := range words {
			if strings.Contains(genre, w) {
				return true
			}
		}
		return false
	}
	var text strings.Builder
	entryBlocks, totalBlocks := 0, 0
	for _, blk := range doc.Blocks {
		if blk.Kind == model.BlockHeading {
			continue
		}
		totalBlocks++
		if blk.Kind == model.BlockEntry {
			entryBlocks++
		}
		if text.Len() < 200000 {
			text.WriteString(blk.RawText)
			text.WriteByte('\n')
		}
	}
	lower := strings.ToLower(text.String())
	countHits := func(keywords []string) int {
		hits := 0
		for _, kw := range keywords {
			if strings.Contains(lower, kw) {
				hits++
			}
		}
		return hits
	}
	if hasGenre("fiction", "novel", "小说", "诗", "戏剧", "drama", "poetry", "童话", "故事", "narrative") {
		scores[model.ProfileFiction] += 3
	}
	dialogue := strings.Count(text.String(), "“") + strings.Count(text.String(), "「") + strings.Count(text.String(), `"`)
	sentences := strings.Count(text.String(), "。") + strings.Count(text.String(), ".") + 1
	if dialogue >= 4 && dialogue*4 >= sentences {
		scores[model.ProfileFiction] += 2
	}
	if countHits([]string{"他说", "她说", "说道", "心想", "仿佛", "忽然", "那一刻", "whispered", "said"}) >= 3 {
		scores[model.ProfileFiction] += 2
	}
	if hasGenre("academic", "paper", "论文", "学术", "研究", "thesis", "journal") {
		scores[model.ProfileAcademic] += 3
	}
	if hits := countHits([]string{"研究方法", "实证", "假设", "文献综述", "样本", "实验", "显著", "理论框架", "方法论", "methodology", "hypothesis", "empirical", "experiment", "dataset", "sample size", "literature review"}); hits >= 4 {
		scores[model.ProfileAcademic] += 2
	} else if hits >= 2 {
		scores[model.ProfileAcademic]++
	}
	if len(doc.Footnotes) >= 3 && len(doc.Footnotes)*4 >= max(1, totalBlocks) {
		scores[model.ProfileAcademic] += 2
	}
	if hasGenre("reference", "manual", "handbook", "工具书", "词典", "手册", "规范", "标准", "指南") {
		scores[model.ProfileReference] += 3
	}
	if totalBlocks >= 4 && entryBlocks*4 >= totalBlocks {
		scores[model.ProfileReference] += 2
	}
	if hits := countHits([]string{"定义", "术语", "参数", "约束", "接口", "返回值", "默认值", "配置项", "规范", "definition", "parameter", "constraint", "interface", "default", "usage"}); hits >= 4 {
		scores[model.ProfileReference] += 2
	} else if hits >= 2 {
		scores[model.ProfileReference]++
	}
	if hasGenre("primary", "经典", "原典", "经卷", "古籍", "原始文献", "经文", "scripture", "classic") {
		scores[model.ProfilePrimarySource] += 3
	}
	best, bestScore := model.ProfileNonfiction, 0
	for _, p := range []string{model.ProfileFiction, model.ProfileAcademic, model.ProfileReference, model.ProfilePrimarySource} {
		if scores[p] > bestScore {
			best, bestScore = p, scores[p]
		}
	}
	return best
}
