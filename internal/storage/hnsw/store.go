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
	mu         sync.RWMutex
	path       string
	graph      *hnswlib.Graph[string]
	meta       map[string]map[string]string
	prov       storage.VectorSpaceMeta
	generation int64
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
		if importErr := s.graph.Import(bytes.NewReader(graphBytes)); importErr != nil {
			return nil, fmt.Errorf("hnsw: import graph: %w", importErr)
		}
		actualGraphHash := sha256Hex(graphBytes)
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
		if mfData, mfErr := os.ReadFile(manifestPath(path)); mfErr == nil && len(mfData) > 0 {
			var mf storeManifest
			if err := json.Unmarshal(mfData, &mf); err != nil {
				return nil, fmt.Errorf("hnsw: decode manifest: %w", err)
			}
			if mf.Count != s.graph.Len() || mf.Count != len(s.meta) {
				return nil, fmt.Errorf("hnsw: manifest count mismatch (manifest=%d graph=%d meta=%d): run 'ardea reindex'", mf.Count, s.graph.Len(), len(s.meta))
			}
			if mf.Dim > 0 && s.graph.Len() > 0 && s.graph.Dims() != mf.Dim {
				return nil, fmt.Errorf("hnsw: manifest dim mismatch (manifest=%d graph=%d): run 'ardea reindex'", mf.Dim, s.graph.Dims())
			}
			if mf.DataSHA256 != "" && mf.DataSHA256 != actualGraphHash {
				return nil, fmt.Errorf("hnsw: manifest graph digest mismatch: run 'ardea reindex'")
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
		} else if mfErr != nil && !errors.Is(mfErr, os.ErrNotExist) {
			return nil, fmt.Errorf("hnsw: read manifest: %w", mfErr)
		}
	case err != nil && !errors.Is(err, os.ErrNotExist):
		return nil, fmt.Errorf("hnsw: stat graph: %w", err)
	}
	return s, nil
}

// Has reports whether id exists in the vector index.
func (s *Store) Has(id string) bool {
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
	if s.prov.Dim > 0 && len(vec) != s.prov.Dim {
		return fmt.Errorf("hnsw: vector dimension %d does not match provenance dimension %d", len(vec), s.prov.Dim)
	}
	if s.prov.Dim == 0 {
		s.prov.Dim = len(vec)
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
			// Bounded over-fetch on large graphs instead of scanning all N nodes unconditionally.
			k = max(topK*16, 256)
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
	makeHit := func(id string, meta map[string]string, vec []float32) storage.SearchHit {
		return storage.SearchHit{
			DocID:     firstNonEmpty(meta["doc_id"], id),
			Kind:      firstNonEmpty(meta["kind"], "section"),
			BookID:    meta["book_id"],
			BookTitle: meta["book_title"],
			SectionID: firstNonEmpty(meta["section_id"], id),
			BlockID:   meta["block_id"],
			AnchorID:  meta["anchor_id"],
			PageLabel: meta["page_label"],
			Snippet:   meta["snippet"],
			Score:     1 - float64(distance(query, vec)),
			Source:    "semantic",
		}
	}
	matched := make([]ranked, 0, len(nodes))
	for _, node := range nodes {
		meta := s.meta[node.Key]
		if filter != nil {
			if _, ok := filter[meta["book_id"]]; !ok {
				continue
			}
		}
		matched = append(matched, ranked{key: node.Key, hit: makeHit(node.Key, meta, node.Value)})
	}
	if filter != nil && s.graph.Len() > 5000 && len(matched) < topK {
		matched = matched[:0]
		for id, meta := range s.meta {
			if _, ok := filter[meta["book_id"]]; !ok {
				continue
			}
			if vec, ok := s.graph.Lookup(id); ok {
				matched = append(matched, ranked{key: id, hit: makeHit(id, meta, vec)})
			}
		}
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
	s.mu.Lock()
	defer s.mu.Unlock()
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

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

var _ storage.VectorIndex = (*Store)(nil)
