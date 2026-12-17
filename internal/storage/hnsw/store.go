//go:build !windows

package hnsw

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/Lan-zk/ardea/internal/storage"
	hnswlib "github.com/coder/hnsw"
)

// Store wraps a pure-Go HNSW graph with string keys and sidecar metadata persistence.
type Store struct {
	mu    sync.RWMutex
	path  string
	graph *hnswlib.Graph[string]
	meta  map[string]map[string]string
}

func metaPath(path string) string {
	return path + ".meta.json"
}

// NewMemoryStore creates an in-memory HNSW index for ephemeral nearest-neighbor search (no disk I/O).
func NewMemoryStore() *Store {
	g := hnswlib.NewGraph[string]()
	g.Rng = rand.New(rand.NewSource(42))
	g.EfSearch = 64
	return &Store{
		graph: g,
		meta:  make(map[string]map[string]string),
	}
}

// Open loads a persisted graph and metadata from path, or starts a new empty
// cosine-distance graph when the file does not exist yet.
func Open(path string) (*Store, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("hnsw: path is required")
	}
	g := hnswlib.NewGraph[string]()
	g.EfSearch = 64
	s := &Store{
		path:  path,
		graph: g,
		meta:  make(map[string]map[string]string),
	}

	info, err := os.Stat(path)
	switch {
	case err == nil && info.Size() > 0:
		f, err := os.Open(path)
		if err != nil {
			return nil, fmt.Errorf("hnsw: open graph: %w", err)
		}
		importErr := s.graph.Import(bufio.NewReader(f))
		_ = f.Close()
		if importErr != nil {
			return nil, fmt.Errorf("hnsw: import graph: %w", importErr)
		}
		data, err := os.ReadFile(metaPath(path))
		switch {
		case err == nil:
			if err := json.Unmarshal(data, &s.meta); err != nil {
				return nil, fmt.Errorf("hnsw: decode metadata: %w", err)
			}
			if s.meta == nil {
				s.meta = make(map[string]map[string]string)
			}
		case errors.Is(err, os.ErrNotExist):
			if s.graph.Len() > 0 {
				return nil, fmt.Errorf("hnsw: missing metadata for non-empty graph: %w", err)
			}
		case err != nil:
			return nil, fmt.Errorf("hnsw: read metadata: %w", err)
		}
	case err != nil && !errors.Is(err, os.ErrNotExist):
		return nil, fmt.Errorf("hnsw: stat graph: %w", err)
	}
	return s, nil
}

// Len returns the number of indexed vectors.
func (s *Store) Len() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.graph == nil {
		return 0
	}
	return s.graph.Len()
}

// Upsert inserts or fully replaces the node identified by id.
func (s *Store) Upsert(id string, vec []float32, meta map[string]string) error {
	if id == "" {
		return errors.New("hnsw: id is required")
	}
	if len(vec) == 0 {
		return errors.New("hnsw: vector is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.graph.Len() > 0 {
		if dims := s.graph.Dims(); dims != len(vec) {
			return fmt.Errorf("hnsw: vector dimension %d does not match index dimension %d", len(vec), dims)
		}
	}
	if _, exists := s.graph.Lookup(id); exists {
		s.rebuildLocked(map[string]struct{}{id: {}})
	}
	vecCopy := make([]float32, len(vec))
	copy(vecCopy, vec)
	s.graph.Add(hnswlib.MakeNode(id, vecCopy))

	metaCopy := make(map[string]string, len(meta))
	for k, v := range meta {
		metaCopy[k] = v
	}
	s.meta[id] = metaCopy
	return nil
}

// DeleteByBook removes every node whose metadata book_id equals bookID.
func (s *Store) DeleteByBook(bookID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	excluded := make(map[string]struct{})
	for id, meta := range s.meta {
		if meta["book_id"] == bookID {
			excluded[id] = struct{}{}
		}
	}
	if len(excluded) == 0 {
		return nil
	}
	s.rebuildLocked(excluded)
	for id := range excluded {
		delete(s.meta, id)
	}
	return nil
}

// rebuildLocked reconstructs the graph without excluded keys. coder/hnsw leaves
// empty higher layers after deleting the last node in a layer (which panics on
// later Search/Add), so deletions rebuild from the remaining vectors instead.
func (s *Store) rebuildLocked(excluded map[string]struct{}) {
	next := hnswlib.NewGraph[string]()
	if s.graph != nil {
		if s.graph.M > 0 {
			next.M = s.graph.M
		}
		if s.graph.Ml > 0 {
			next.Ml = s.graph.Ml
		}
		if s.graph.EfSearch > 0 {
			next.EfSearch = s.graph.EfSearch
		}
		if s.graph.Distance != nil {
			next.Distance = s.graph.Distance
		}
	}
	ids := make([]string, 0, len(s.meta))
	for id := range s.meta {
		if _, skip := excluded[id]; !skip {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	for _, id := range ids {
		vec, ok := s.graph.Lookup(id)
		if !ok {
			continue
		}
		vecCopy := make([]float32, len(vec))
		copy(vecCopy, vec)
		next.Add(hnswlib.MakeNode(id, vecCopy))
	}
	s.graph = next
}

// Search returns the topK nearest neighbors, optionally restricted to filterBookIDs.
// Score is cosine similarity (1 - cosine distance); Source is always "semantic".
func (s *Store) Search(query []float32, topK int, filterBookIDs []string) ([]storage.SearchHit, error) {
	if len(query) == 0 {
		return nil, errors.New("hnsw: query vector is required")
	}
	if topK <= 0 {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.graph.Len() == 0 {
		return nil, nil
	}
	if dims := s.graph.Dims(); dims != len(query) {
		return nil, fmt.Errorf("hnsw: query dimension %d does not match index dimension %d", len(query), dims)
	}

	var filter map[string]struct{}
	if len(filterBookIDs) > 0 {
		filter = make(map[string]struct{}, len(filterBookIDs))
		for _, id := range filterBookIDs {
			filter[id] = struct{}{}
		}
	}

	distance := s.graph.Distance
	if distance == nil {
		distance = hnswlib.CosineDistance
	}

	var nodes []hnswlib.Node[string]
	if s.graph.Len() <= 5000 {
		nodes = make([]hnswlib.Node[string], 0, len(s.meta))
		for id, meta := range s.meta {
			if filter != nil {
				if _, ok := filter[meta["book_id"]]; !ok {
					continue
				}
			}
			if vec, ok := s.graph.Lookup(id); ok {
				nodes = append(nodes, hnswlib.MakeNode(id, vec))
			}
		}
	} else {
		k := topK
		if filter != nil {
			// Filtered queries need enough candidates so filtering still yields topK hits.
			k = s.graph.Len()
		}
		if k > s.graph.Len() {
			k = s.graph.Len()
		}
		nodes = s.graph.Search(query, k)
	}

	type ranked struct {
		key string
		hit storage.SearchHit
	}
	matched := make([]ranked, 0, len(nodes))
	for _, node := range nodes {
		meta := s.meta[node.Key]
		if filter != nil {
			if _, ok := filter[meta["book_id"]]; !ok {
				continue
			}
		}
		hit := storage.SearchHit{
			DocID:     firstNonEmpty(meta["doc_id"], node.Key),
			Kind:      firstNonEmpty(meta["kind"], "section"),
			BookID:    meta["book_id"],
			BookTitle: meta["book_title"],
			SectionID: firstNonEmpty(meta["section_id"], node.Key),
			BlockID:   meta["block_id"],
			AnchorID:  meta["anchor_id"],
			PageLabel: meta["page_label"],
			Snippet:   meta["snippet"],
			Score:     1 - float64(distance(query, node.Value)),
			Source:    "semantic",
		}
		matched = append(matched, ranked{key: node.Key, hit: hit})
	}
	sort.SliceStable(matched, func(i, j int) bool {
		if matched[i].hit.Score == matched[j].hit.Score {
			return matched[i].key < matched[j].key
		}
		return matched[i].hit.Score > matched[j].hit.Score
	})
	if len(matched) > topK {
		matched = matched[:topK]
	}
	hits := make([]storage.SearchHit, len(matched))
	for i, m := range matched {
		hits[i] = m.hit
	}
	return hits, nil
}

// Save atomically persists the HNSW graph and its metadata sidecar.
func (s *Store) Save() error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.graph == nil {
		return errors.New("hnsw: store is not open")
	}
	metaBytes, err := json.Marshal(s.meta)
	if err != nil {
		return fmt.Errorf("hnsw: marshal metadata: %w", err)
	}
	if err := writeFileAtomic(s.path, func(w io.Writer) error {
		return s.graph.Export(w)
	}); err != nil {
		return fmt.Errorf("hnsw: save graph: %w", err)
	}
	if err := writeFileAtomic(metaPath(s.path), func(w io.Writer) error {
		_, err := w.Write(metaBytes)
		return err
	}); err != nil {
		return fmt.Errorf("hnsw: save metadata: %w", err)
	}
	return nil
}

// Close releases the store. The graph is in-memory, so call Save explicitly to persist changes.
func (s *Store) Close() error {
	return nil
}

func writeFileAtomic(path string, write func(io.Writer) error) (retErr error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() {
		if retErr != nil {
			_ = os.Remove(tmpName)
		}
	}()
	bw := bufio.NewWriter(tmp)
	if retErr = write(bw); retErr != nil {
		_ = tmp.Close()
		return retErr
	}
	if retErr = bw.Flush(); retErr != nil {
		_ = tmp.Close()
		return retErr
	}
	if retErr = tmp.Sync(); retErr != nil {
		_ = tmp.Close()
		return retErr
	}
	if retErr = tmp.Close(); retErr != nil {
		return retErr
	}
	if retErr = os.Rename(tmpName, path); retErr != nil {
		return retErr
	}
	return nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

var _ storage.VectorIndex = (*Store)(nil)
