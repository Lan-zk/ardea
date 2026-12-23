package embeddings

import (
	"cmp"
	"container/heap"
	"errors"
	"slices"
	"strings"
)

type Match struct {
	Row   Row
	Score float64
}

func compare(a, b Match) int {
	if n := cmp.Compare(b.Score, a.Score); n != 0 {
		return n
	}
	return strings.Compare(a.Row.RowID, b.Row.RowID)
}

type worstFirst []Match

func (h worstFirst) Len() int           { return len(h) }
func (h worstFirst) Less(i, j int) bool { return compare(h[i], h[j]) > 0 }
func (h worstFirst) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *worstFirst) Push(x any)        { *h = append(*h, x.(Match)) }
func (h *worstFirst) Pop() any          { old := *h; *h = old[:len(old)-1]; return old[len(old)-1] }

type Walk func(visit func(Row, []float32) error) error

// ExactTopK retains only k matches, including when scanning an in-memory index.
func ExactTopK(walk Walk, query []float32, k int, books []string) ([]Match, error) {
	if k <= 0 {
		return nil, nil
	}
	qn, err := norm(query)
	if err != nil {
		return nil, err
	}
	filter := map[string]bool{}
	for _, id := range books {
		filter[id] = true
	}
	var h worstFirst
	err = walk(func(r Row, v []float32) error {
		if len(v) != len(query) {
			return errors.New("query dimension mismatch")
		}
		if len(filter) > 0 && !filter[r.BookID] {
			return nil
		}
		vn, err := norm(v)
		if err != nil {
			return err
		}
		var dot float64
		for i, x := range v {
			dot += float64(query[i]) * float64(x)
		}
		hit := Match{Row: r, Score: dot / (qn * vn)}
		if len(h) < k {
			heap.Push(&h, hit)
		} else if compare(hit, h[0]) < 0 {
			h[0] = hit
			heap.Fix(&h, 0)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(h, compare)
	return h, nil
}

func ExactTopKScan(dir string, query []float32, k int, books []string) ([]Match, error) {
	m, err := ReadManifest(dir)
	if err != nil {
		return nil, err
	}
	return ExactTopK(func(visit func(Row, []float32) error) error { return Stream(dir, m, visit) }, query, k, books)
}
