package llm

import (
	"hash/fnv"
	"math"
	"strings"
	"unicode"
)

// LocalEmbedder provides a deterministic, zero-API-cost, pure-Go 256-dim signed feature-hashing
// embedding over CJK unigrams/bigrams and lowercased ASCII words.
type LocalEmbedder struct {
	Dim int
}

// NewLocalEmbedder creates a LocalEmbedder with the given dimension (default 256).
func NewLocalEmbedder(dim int) *LocalEmbedder {
	if dim <= 0 {
		dim = 256
	}
	return &LocalEmbedder{Dim: dim}
}

// EmbedTexts computes normalized embeddings for each input string.
func (e *LocalEmbedder) EmbedTexts(texts []string) [][]float32 {
	out := make([][]float32, len(texts))
	for i, t := range texts {
		out[i] = e.embedOne(t)
	}
	return out
}

func (e *LocalEmbedder) embedOne(text string) []float32 {
	vec := make([]float32, e.Dim)
	var wordBuf strings.Builder
	var prevCJK rune

	flushWord := func() {
		if wordBuf.Len() == 0 {
			return
		}
		addFeature(vec, "w:"+wordBuf.String(), 1.0)
		wordBuf.Reset()
	}

	for _, r := range strings.ToLower(text) {
		if unicode.Is(unicode.Han, r) {
			flushWord()
			addFeature(vec, "c:"+string(r), 1.0)
			if prevCJK != 0 {
				addFeature(vec, "b:"+string([]rune{prevCJK, r}), 1.4)
			}
			prevCJK = r
			continue
		}
		prevCJK = 0
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			wordBuf.WriteRune(r)
		} else {
			flushWord()
		}
	}
	flushWord()

	var norm float64
	for _, v := range vec {
		norm += float64(v) * float64(v)
	}
	if norm == 0 {
		vec[0] = 1.0
		return vec
	}
	inv := float32(1.0 / math.Sqrt(norm))
	for i := range vec {
		vec[i] *= inv
	}
	return vec
}

func addFeature(vec []float32, feat string, weight float32) {
	h := fnv.New64a()
	_, _ = h.Write([]byte(feat))
	sum := h.Sum64()
	idx := int(sum % uint64(len(vec)))
	sign := float32(1.0)
	if (sum>>63)&1 == 1 {
		sign = -1.0
	}
	vec[idx] += sign * weight
}
