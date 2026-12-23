//go:build !windows

package hnsw

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/Lan-zk/ardea/internal/storage"
	"github.com/Lan-zk/ardea/internal/storage/embeddings"
	hnswlib "github.com/coder/hnsw"
)

// Store wraps a pure-Go HNSW graph with string keys and sidecar metadata persistence.
type Store struct {
	mu         sync.RWMutex
	path       string
	graph      *hnswlib.Graph[string]
	meta       map[string]map[string]string
	prov       storage.VectorSpaceMeta
	generation int64
	lazy       *storeManifest
}

type storeManifest struct {
	Generation  int64                   `json:"generation"`
	Count       int                     `json:"count"`
	Dim         int                     `json:"dim"`
	IDsSHA256   string                  `json:"ids_sha256,omitempty"`
	DataSHA256  string                  `json:"data_sha256,omitempty"`
	MetaSHA256  string                  `json:"meta_sha256,omitempty"`
	SpaceSHA256 string                  `json:"space_sha256,omitempty"`
	Provenance  storage.VectorSpaceMeta `json:"provenance,omitempty"`
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func hashIDSet(meta map[string]map[string]string) string {
	ids := make([]string, 0, len(meta))
	for id := range meta {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	h := sha256.New()
	for _, id := range ids {
		h.Write([]byte(id))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func metaPath(path string) string {
	return path + ".meta.json"
}

func spacePath(path string) string {
	return path + ".space.json"
}

func manifestPath(path string) string {
	return path + ".manifest.json"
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

// OpenLazy reads only the persisted descriptor. An untouched lazy handle
// must never overwrite a graph on Close or Save.
func OpenLazy(path string) (*Store, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("hnsw: path is required")
	}
	data, err := os.ReadFile(manifestPath(path))
	if os.IsNotExist(err) {
		if _, e := os.Stat(path); os.IsNotExist(e) {
			return Open(path)
		}
		return nil, errors.New("hnsw: missing manifest, run ardea reindex")
	}
	if err != nil {
		return nil, err
	}
	var m storeManifest
	if err = json.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	if m.Count < 0 || (m.Count > 0 && (m.Dim <= 0 || m.Provenance.Dim != m.Dim)) || m.DataSHA256 == "" {
		return nil, errors.New("hnsw: invalid manifest, run ardea reindex")
	}
	return &Store{path: path, lazy: &m, prov: m.Provenance, generation: m.Generation}, nil
}

func (s *Store) EnsureLoaded() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lazy == nil {
		return nil
	}
	loaded, err := Open(s.path)
	if err != nil {
		return err
	}
	if loaded.generation != s.lazy.Generation || loaded.prov != s.prov || loaded.graph.Len() != s.lazy.Count {
		return errors.New("hnsw: graph changed since open, run ardea reindex")
	}
	s.graph, s.meta, s.lazy = loaded.graph, loaded.meta, nil
	return nil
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
		graphBytes, readErr := os.ReadFile(path)
		if readErr != nil {
			return nil, fmt.Errorf("hnsw: read graph: %w", readErr)
		}
		actualGraphHash := sha256Hex(graphBytes)
		raw, err := os.ReadFile(manifestPath(path))
		hasManifest := err == nil
		var mf storeManifest
		if hasManifest {
			if err = json.Unmarshal(raw, &mf); err != nil {
				return nil, fmt.Errorf("hnsw: decode manifest: %w", err)
			}
			if mf.DataSHA256 != actualGraphHash {
				return nil, errors.New("hnsw: graph digest mismatch, run ardea reindex")
			}
		} else if !os.IsNotExist(err) {
			return nil, fmt.Errorf("hnsw: read manifest: %w", err)
		}
		if importErr := s.graph.Import(bytes.NewReader(graphBytes)); importErr != nil {
			return nil, fmt.Errorf("hnsw: import graph: %w", importErr)
		}
		var actualMetaHash string
		data, err := os.ReadFile(metaPath(path))
		switch {
		case err == nil:
			actualMetaHash = sha256Hex(data)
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
		if len(s.meta) != s.graph.Len() {
			return nil, fmt.Errorf("hnsw: graph/meta count mismatch (graph=%d meta=%d): run 'ardea reindex'", s.graph.Len(), len(s.meta))
		}
		for id := range s.meta {
			if _, ok := s.graph.Lookup(id); !ok {
				return nil, fmt.Errorf("hnsw: metadata id %q missing from graph: run 'ardea reindex'", id)
			}
		}
		var actualSpaceHash string
		if spData, spErr := os.ReadFile(spacePath(path)); spErr == nil && len(spData) > 0 {
			actualSpaceHash = sha256Hex(spData)
			if err := json.Unmarshal(spData, &s.prov); err != nil {
				return nil, fmt.Errorf("hnsw: decode vector space provenance: %w", err)
			}
			if s.prov.Dim > 0 && s.graph.Len() > 0 && s.graph.Dims() != s.prov.Dim {
				return nil, fmt.Errorf("hnsw: vector space dim mismatch (space=%d graph=%d): run 'ardea reindex'", s.prov.Dim, s.graph.Dims())
			}
		} else if spErr != nil && !errors.Is(spErr, os.ErrNotExist) {
			return nil, fmt.Errorf("hnsw: read vector space provenance: %w", spErr)
		}
		// Eager Open also supports inspecting legacy indexes. Without a
		// descriptor, leave provenance incomplete so semantic use is rejected.
		if !hasManifest {
			s.prov = storage.VectorSpaceMeta{Dim: s.graph.Dims()}
			return s, nil
		}
		if mf.Count != s.graph.Len() || mf.Count != len(s.meta) {
			return nil, fmt.Errorf("hnsw: manifest count mismatch (manifest=%d graph=%d meta=%d): run 'ardea reindex'", mf.Count, s.graph.Len(), len(s.meta))
		}
		if mf.Dim > 0 && s.graph.Len() > 0 && s.graph.Dims() != mf.Dim {
			return nil, fmt.Errorf("hnsw: manifest dim mismatch (manifest=%d graph=%d): run 'ardea reindex'", mf.Dim, s.graph.Dims())
		}
		if mf.MetaSHA256 != "" && mf.MetaSHA256 != actualMetaHash {
			return nil, fmt.Errorf("hnsw: manifest metadata digest mismatch: run 'ardea reindex'")
		}
		if mf.IDsSHA256 != "" && mf.IDsSHA256 != hashIDSet(s.meta) {
			return nil, fmt.Errorf("hnsw: manifest id-set mismatch: run 'ardea reindex'")
		}
		if mf.DataSHA256 != "" && mf.SpaceSHA256 != actualSpaceHash {
			return nil, fmt.Errorf("hnsw: manifest space provenance digest mismatch: run 'ardea reindex'")
		}
		if s.prov != (storage.VectorSpaceMeta{}) && mf.Provenance != (storage.VectorSpaceMeta{}) && s.prov != mf.Provenance {
			return nil, fmt.Errorf("hnsw: manifest provenance mismatch with space sidecar: run 'ardea reindex'")
		}
		if s.prov == (storage.VectorSpaceMeta{}) && mf.Provenance != (storage.VectorSpaceMeta{}) {
			s.prov = mf.Provenance
		}
		s.generation = mf.Generation
	case err == nil:
		return nil, errors.New("hnsw: empty graph file, run ardea reindex")
	case err != nil && !errors.Is(err, os.ErrNotExist):
		return nil, fmt.Errorf("hnsw: stat graph: %w", err)
	}
	return s, nil
}

// Has reports whether id exists in the vector index.
func (s *Store) Has(id string) bool {
	if s.EnsureLoaded() != nil {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, ok := s.meta[id]
	return ok
}

// Provenance returns the recorded vector space metadata for this index.
func (s *Store) Provenance() storage.VectorSpaceMeta {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.prov
}

// SetProvenance records or verifies vector space compatibility when vectors already exist.
func (s *Store) SetProvenance(meta storage.VectorSpaceMeta) error {
	if err := s.EnsureLoaded(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if meta.Dim == 0 && s.prov.Dim > 0 {
		meta.Dim = s.prov.Dim
	}
	if s.graph != nil && s.graph.Len() > 0 && s.prov != (storage.VectorSpaceMeta{}) {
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

// Len returns the number of indexed vectors.
func (s *Store) Len() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.lazy != nil {
		return s.lazy.Count
	}
	if s.graph == nil {
		return 0
	}
	return s.graph.Len()
}

type BatchItem = storage.BatchItem

func (s *Store) Upsert(id string, vec []float32, meta map[string]string) error {
	return s.BatchUpsert([]BatchItem{{ID: id, Vec: vec, Meta: meta}})
}

func (s *Store) BatchUpsert(items []BatchItem) error {
	if err := s.EnsureLoaded(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	dim := s.prov.Dim
	if s.graph.Len() > 0 {
		dim = s.graph.Dims()
	}
	seen := map[string]bool{}
	excluded := map[string]struct{}{}
	for _, it := range items {
		if it.ID == "" || seen[it.ID] {
			return errors.New("hnsw: empty or duplicate id")
		}
		seen[it.ID] = true
		if dim == 0 {
			dim = len(it.Vec)
		}
		if err := embeddings.ValidateVector(it.Vec, dim); err != nil {
			return err
		}
		if _, exists := s.meta[it.ID]; exists {
			excluded[it.ID] = struct{}{}
		}
	}
	s.prov.Dim = dim
	if len(excluded) > 0 {
		s.rebuildLocked(excluded)
	}
	for _, it := range items {
		s.graph.Add(hnswlib.MakeNode(it.ID, slices.Clone(it.Vec)))
		s.meta[it.ID] = maps.Clone(it.Meta)
	}
	return nil
}

func (s *Store) Lookup(id string) ([]float32, bool) {
	if s.EnsureLoaded() != nil {
		return nil, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	v, ok := s.graph.Lookup(id)
	return slices.Clone(v), ok
}

// DeleteByBook removes every node whose metadata book_id equals bookID.
func (s *Store) DeleteByBook(bookID string) error {
	if err := s.EnsureLoaded(); err != nil {
		return err
	}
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
	if err := s.EnsureLoaded(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.graph.Len() == 0 {
		return nil, nil
	}
	if s.graph.Dims() != len(query) {
		return nil, errors.New("hnsw: query dimension mismatch")
	}
	matches, err := embeddings.ExactTopK(func(visit func(embeddings.Row, []float32) error) error {
		emit := func(id string, v []float32) error {
			meta := s.meta[id]
			return visit(embeddings.Row{RowID: id, BookID: meta["book_id"], Meta: meta}, v)
		}
		if filterBookIDs != nil || s.graph.Len() <= 5000 {
			for id := range s.meta {
				vec, ok := s.graph.Lookup(id)
				if !ok {
					return fmt.Errorf("hnsw: missing vector %s", id)
				}
				if err := emit(id, vec); err != nil {
					return err
				}
			}
		} else {
			for _, n := range s.graph.Search(query, min(topK, s.graph.Len())) {
				if err := emit(n.Key, n.Value); err != nil {
					return err
				}
			}
		}
		return nil
	}, query, topK, filterBookIDs)
	if err != nil {
		return nil, err
	}
	hits := make([]storage.SearchHit, len(matches))
	for i, m := range matches {
		hits[i] = storage.VectorHit(m.Row.RowID, m.Row.Meta, m.Score)
	}
	return hits, nil
}

// Save atomically persists the HNSW graph and its metadata sidecar.
func (s *Store) Save() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lazy != nil {
		return nil
	}
	if s.graph == nil {
		return errors.New("hnsw: store is not open")
	}
	if len(s.meta) != s.graph.Len() {
		return fmt.Errorf("hnsw: graph/meta count mismatch (%d != %d)", s.graph.Len(), len(s.meta))
	}
	for id := range s.meta {
		if _, ok := s.graph.Lookup(id); !ok {
			return fmt.Errorf("hnsw: metadata id %q missing from graph", id)
		}
	}
	var graphBuf bytes.Buffer
	if err := s.graph.Export(&graphBuf); err != nil {
		return fmt.Errorf("hnsw: export graph: %w", err)
	}
	graphBytes := graphBuf.Bytes()
	metaBytes, err := json.Marshal(s.meta)
	if err != nil {
		return fmt.Errorf("hnsw: marshal metadata: %w", err)
	}
	if err := writeFileAtomic(s.path, func(w io.Writer) error {
		_, err := w.Write(graphBytes)
		return err
	}); err != nil {
		return fmt.Errorf("hnsw: save graph: %w", err)
	}
	if err := writeFileAtomic(metaPath(s.path), func(w io.Writer) error {
		_, err := w.Write(metaBytes)
		return err
	}); err != nil {
		return fmt.Errorf("hnsw: save metadata: %w", err)
	}
	var spaceHash string
	if s.prov != (storage.VectorSpaceMeta{}) {
		provBytes, err := json.Marshal(s.prov)
		if err != nil {
			return fmt.Errorf("hnsw: marshal vector space provenance: %w", err)
		}
		spaceHash = sha256Hex(provBytes)
		if err := writeFileAtomic(spacePath(s.path), func(w io.Writer) error {
			_, err := w.Write(provBytes)
			return err
		}); err != nil {
			return fmt.Errorf("hnsw: save vector space provenance: %w", err)
		}
	} else if err := os.Remove(spacePath(s.path)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("hnsw: remove stale vector space provenance: %w", err)
	}
	s.generation++
	mf := storeManifest{
		Generation:  s.generation,
		Count:       s.graph.Len(),
		Dim:         s.graph.Dims(),
		IDsSHA256:   hashIDSet(s.meta),
		DataSHA256:  sha256Hex(graphBytes),
		MetaSHA256:  sha256Hex(metaBytes),
		SpaceSHA256: spaceHash,
		Provenance:  s.prov,
	}
	if mf.Dim == 0 {
		mf.Dim = s.prov.Dim
	}
	mfBytes, err := json.Marshal(mf)
	if err != nil {
		return fmt.Errorf("hnsw: marshal manifest: %w", err)
	}
	if err := writeFileAtomic(manifestPath(s.path), func(w io.Writer) error {
		_, err := w.Write(mfBytes)
		return err
	}); err != nil {
		return fmt.Errorf("hnsw: save manifest: %w", err)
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

var _ storage.VectorIndex = (*Store)(nil)
