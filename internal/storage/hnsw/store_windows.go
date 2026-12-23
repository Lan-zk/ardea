//go:build windows

package hnsw

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/Lan-zk/ardea/internal/storage"
	"github.com/Lan-zk/ardea/internal/storage/embeddings"
)

// A saved index scans directly from disk. Only mutation materializes its vectors.
type Store struct {
	mu    sync.RWMutex
	path  string
	prov  storage.VectorSpaceMeta
	disk  *embeddings.Manifest
	items map[string]BatchItem
}
type BatchItem = storage.BatchItem

func NewMemoryStore() *Store { return &Store{items: map[string]BatchItem{}} }

func OpenLazy(path string) (*Store, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("empty vector index path")
	}
	s := NewMemoryStore()
	s.path = path
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return s, nil
	}
	m, err := embeddings.ReadManifest(path)
	if err != nil {
		return nil, fmt.Errorf("open vector shard, run ardea reindex: %w", err)
	}
	b, _ := json.Marshal(m.SpaceMeta)
	if m.SpaceID != fmt.Sprintf("%x", sha256.Sum256(b)) || m.Kind != "cache" {
		return nil, errors.New("invalid cache provenance, run ardea reindex")
	}
	s.disk, s.prov, s.items = &m, m.SpaceMeta, nil
	return s, nil
}

func Open(path string) (*Store, error) {
	s, err := OpenLazy(path)
	if err != nil {
		return nil, err
	}
	if s.disk != nil {
		if err = embeddings.Stream(path, *s.disk, nil); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func (s *Store) EnsureLoaded() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadLocked()
}

func (s *Store) loadLocked() error {
	if s.disk == nil {
		return nil
	}
	items := map[string]BatchItem{}
	err := embeddings.Stream(s.path, *s.disk, func(r embeddings.Row, v []float32) error {
		items[r.RowID] = BatchItem{ID: r.RowID, Vec: slices.Clone(v), Meta: r.Meta}
		return nil
	})
	if err != nil {
		return err
	}
	s.items, s.disk = items, nil
	return nil
}

func (s *Store) Lookup(id string) ([]float32, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.loadLocked() != nil {
		return nil, false
	}
	it, ok := s.items[id]
	return slices.Clone(it.Vec), ok
}

func (s *Store) Has(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.loadLocked() != nil {
		return false
	}
	_, ok := s.items[id]
	return ok
}

func (s *Store) Len() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.disk != nil {
		return s.disk.Count
	}
	return len(s.items)
}

func (s *Store) Provenance() storage.VectorSpaceMeta {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.prov
}

func (s *Store) SetProvenance(meta storage.VectorSpaceMeta) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.loadLocked(); err != nil {
		return err
	}
	if meta.Dim == 0 && s.prov.Dim > 0 {
		meta.Dim = s.prov.Dim
	}
	if len(s.items) > 0 && s.prov != (storage.VectorSpaceMeta{}) {
		if mismatch, reason := vectorSpaceMismatch(s.prov, meta); mismatch {
			return fmt.Errorf("hnsw: vector space mismatch: %s", reason)
		}
	}
	s.prov = meta
	return nil
}

func vectorSpaceMismatch(existing, incoming storage.VectorSpaceMeta) (bool, string) {
	if existing.Provider != "" && incoming.Provider != "" && existing.Provider != incoming.Provider {
		return true, fmt.Sprintf("provider %q != %q", existing.Provider, incoming.Provider)
	}
	if existing.BaseURL != "" && incoming.BaseURL != "" && existing.BaseURL != incoming.BaseURL {
		return true, fmt.Sprintf("base_url %q != %q", existing.BaseURL, incoming.BaseURL)
	}
	if existing.Model != "" && incoming.Model != "" && existing.Model != incoming.Model {
		return true, fmt.Sprintf("model %q != %q", existing.Model, incoming.Model)
	}
	if existing.InputVersion != "" && incoming.InputVersion != "" && existing.InputVersion != incoming.InputVersion {
		return true, fmt.Sprintf("input_version %q != %q", existing.InputVersion, incoming.InputVersion)
	}
	if existing.Dim > 0 && incoming.Dim > 0 && existing.Dim != incoming.Dim {
		return true, fmt.Sprintf("dim %d != %d", existing.Dim, incoming.Dim)
	}
	return false, ""
}

func (s *Store) Upsert(id string, v []float32, meta map[string]string) error {
	return s.BatchUpsert([]BatchItem{{ID: id, Vec: v, Meta: meta}})
}

func (s *Store) BatchUpsert(items []BatchItem) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.loadLocked(); err != nil {
		return err
	}
	dim := s.prov.Dim
	seen := map[string]bool{}
	for _, it := range items {
		if it.ID == "" || seen[it.ID] {
			return errors.New("empty or duplicate id")
		}
		seen[it.ID] = true
		if dim == 0 {
			dim = len(it.Vec)
		}
		if err := embeddings.ValidateVector(it.Vec, dim); err != nil {
			return err
		}
	}
	s.prov.Dim = dim
	for _, it := range items {
		s.items[it.ID] = BatchItem{ID: it.ID, Vec: slices.Clone(it.Vec), Meta: maps.Clone(it.Meta)}
	}
	return nil
}

func (s *Store) DeleteByBook(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.loadLocked(); err != nil {
		return err
	}
	for key, it := range s.items {
		if it.Meta["book_id"] == id {
			delete(s.items, key)
		}
	}
	return nil
}

func (s *Store) Search(q []float32, k int, books []string) ([]storage.SearchHit, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	matches, err := embeddings.ExactTopK(func(visit func(embeddings.Row, []float32) error) error {
		if s.disk != nil {
			return embeddings.Stream(s.path, *s.disk, visit)
		}
		for id, it := range s.items {
			if err := visit(embeddings.Row{RowID: id, BookID: it.Meta["book_id"], Meta: it.Meta}, it.Vec); err != nil {
				return err
			}
		}
		return nil
	}, q, k, books)
	if err != nil {
		return nil, err
	}
	hits := make([]storage.SearchHit, len(matches))
	for i, m := range matches {
		hits[i] = storage.VectorHit(m.Row.RowID, m.Row.Meta, m.Score)
	}
	return hits, nil
}

func (s *Store) Save() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.disk != nil {
		return nil
	}
	if s.path == "" {
		return errors.New("missing storage path")
	}
	ids := slices.Sorted(maps.Keys(s.items))
	rows := make([]embeddings.Row, len(ids))
	vecs := make([][]float32, len(ids))
	for i, id := range ids {
		it := s.items[id]
		rows[i] = embeddings.Row{RowIndex: i, RowID: id, BookID: it.Meta["book_id"], SectionID: it.Meta["section_id"], Meta: it.Meta}
		vecs[i] = it.Vec
	}
	b, _ := json.Marshal(s.prov)
	m := embeddings.Manifest{Generation: rand.Text(), Kind: "cache", SpaceID: fmt.Sprintf("%x", sha256.Sum256(b)), SpaceMeta: s.prov, Dim: s.prov.Dim}
	tmp := s.path + ".tmp-" + m.Generation
	if err := embeddings.WriteShardAtomic(tmp, m, rows, vecs); err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	next, err := embeddings.ReadManifest(tmp)
	if err != nil {
		return err
	}
	old := s.path + ".old-" + m.Generation
	err = os.Rename(s.path, old)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if err = os.Rename(tmp, s.path); err != nil {
		_ = os.Rename(old, s.path)
		return err
	}
	_ = os.RemoveAll(old)
	s.items, s.disk = nil, &next
	return nil
}

func (s *Store) Close() error { return nil }

var _ storage.VectorIndex = (*Store)(nil)
