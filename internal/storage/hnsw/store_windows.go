//go:build windows

package hnsw

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/Lan-zk/ardea/internal/storage"
)

type persistedRecord struct {
	Vec  []float32         `json:"vec"`
	Meta map[string]string `json:"meta,omitempty"`
}

// Store implements storage.VectorIndex on Windows using a pure-Go cosine index
// (avoiding coder/hnsw's Unix-only renameio dependency).
type Store struct {
	mu         sync.RWMutex
	path       string
	vecs       map[string][]float32
	meta       map[string]map[string]string
	prov       storage.VectorSpaceMeta
	dim        int
	generation int64
}

type storeManifest struct {
	Generation  int64                   `json:"generation"`
	Count       int                     `json:"count"`
	Dim         int                     `json:"dim"`
	IDsSHA256   string                  `json:"ids_sha256,omitempty"`
	DataSHA256  string                  `json:"data_sha256,omitempty"`
	SpaceSHA256 string                  `json:"space_sha256,omitempty"`
	Provenance  storage.VectorSpaceMeta `json:"provenance,omitempty"`
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func hashVecIDs(vecs map[string][]float32) string {
	ids := make([]string, 0, len(vecs))
	for id := range vecs {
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

func spacePath(path string) string {
	return path + ".space.json"
}

func manifestPath(path string) string {
	return path + ".manifest.json"
}

// NewMemoryStore creates an in-memory vector index for ephemeral nearest-neighbor search.
func NewMemoryStore() *Store {
	return &Store{
		vecs: make(map[string][]float32),
		meta: make(map[string]map[string]string),
	}
}

func Open(path string) (*Store, error) {
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("hnsw: store path is empty")
	}
	s := &Store{
		path: path,
		vecs: make(map[string][]float32),
		meta: make(map[string]map[string]string),
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return s, nil
		}
		return nil, fmt.Errorf("hnsw: read %s: %w", path, err)
	}
	var actualDataHash string
	if len(data) > 0 {
		actualDataHash = sha256Hex(data)
		var saved map[string]persistedRecord
		if err := json.Unmarshal(data, &saved); err != nil {
			return nil, fmt.Errorf("hnsw: decode %s: %w", path, err)
		}
		for id, rec := range saved {
			if len(rec.Vec) == 0 {
				return nil, fmt.Errorf("hnsw: empty vector for %q", id)
			}
			if s.dim == 0 {
				s.dim = len(rec.Vec)
			} else if len(rec.Vec) != s.dim {
				return nil, fmt.Errorf("hnsw: mixed dimensions in %s (%d != %d): run 'ardea reindex'", path, len(rec.Vec), s.dim)
			}
			s.vecs[id] = rec.Vec
			if rec.Meta != nil {
				s.meta[id] = rec.Meta
			}
		}
	}
	var actualSpaceHash string
	if spData, spErr := os.ReadFile(spacePath(path)); spErr == nil && len(spData) > 0 {
		actualSpaceHash = sha256Hex(spData)
		if err := json.Unmarshal(spData, &s.prov); err != nil {
			return nil, fmt.Errorf("hnsw: decode vector space provenance: %w", err)
		}
		if s.prov.Dim > 0 && s.dim > 0 && s.prov.Dim != s.dim {
			return nil, fmt.Errorf("hnsw: vector space dim mismatch (space=%d vecs=%d): run 'ardea reindex'", s.prov.Dim, s.dim)
		}
	} else if spErr != nil && !os.IsNotExist(spErr) {
		return nil, fmt.Errorf("hnsw: read vector space provenance: %w", spErr)
	}
	if mfData, mfErr := os.ReadFile(manifestPath(path)); mfErr == nil && len(mfData) > 0 {
		var mf storeManifest
		if err := json.Unmarshal(mfData, &mf); err != nil {
			return nil, fmt.Errorf("hnsw: decode manifest: %w", err)
		}
		if mf.Count != len(s.vecs) {
			return nil, fmt.Errorf("hnsw: manifest count mismatch (manifest=%d vecs=%d): run 'ardea reindex'", mf.Count, len(s.vecs))
		}
		if mf.Dim > 0 && s.dim > 0 && mf.Dim != s.dim {
			return nil, fmt.Errorf("hnsw: manifest dim mismatch (manifest=%d vecs=%d): run 'ardea reindex'", mf.Dim, s.dim)
		}
		if mf.DataSHA256 != "" && mf.DataSHA256 != actualDataHash {
			return nil, fmt.Errorf("hnsw: manifest data digest mismatch: run 'ardea reindex'")
		}
		if mf.IDsSHA256 != "" && mf.IDsSHA256 != hashVecIDs(s.vecs) {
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
	} else if mfErr != nil && !os.IsNotExist(mfErr) {
		return nil, fmt.Errorf("hnsw: read manifest: %w", mfErr)
	}
	return s, nil
}

func (s *Store) Has(id string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, ok := s.vecs[id]
	return ok
}

func (s *Store) Provenance() storage.VectorSpaceMeta {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.prov
}

func (s *Store) SetProvenance(meta storage.VectorSpaceMeta) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if meta.Dim == 0 && s.prov.Dim > 0 {
		meta.Dim = s.prov.Dim
	}
	if len(s.vecs) > 0 && s.prov != (storage.VectorSpaceMeta{}) {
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

func (s *Store) Len() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.vecs)
}

func (s *Store) Upsert(id string, vec []float32, meta map[string]string) error {
	if id == "" {
		return fmt.Errorf("hnsw: vector id is empty")
	}
	if len(vec) == 0 {
		return fmt.Errorf("hnsw: vector %q is empty", id)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dim > 0 && len(vec) != s.dim {
		return fmt.Errorf("hnsw: vector dimension %d does not match index dimension %d", len(vec), s.dim)
	}
	if s.prov.Dim > 0 && len(vec) != s.prov.Dim {
		return fmt.Errorf("hnsw: vector dimension %d does not match provenance dimension %d", len(vec), s.prov.Dim)
	}
	if s.dim == 0 {
		s.dim = len(vec)
	}
	if s.prov.Dim == 0 {
		s.prov.Dim = len(vec)
	}
	s.vecs[id] = append([]float32(nil), vec...)
	cp := make(map[string]string, len(meta))
	for k, v := range meta {
		cp[k] = v
	}
	s.meta[id] = cp
	return nil
}

func (s *Store) DeleteByBook(bookID string) error {
	if bookID == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, m := range s.meta {
		if m["book_id"] == bookID {
			delete(s.meta, id)
			delete(s.vecs, id)
		}
	}
	if len(s.vecs) == 0 {
		s.dim = 0
	}
	return nil
}

func (s *Store) Search(query []float32, topK int, filterBookIDs []string) ([]storage.SearchHit, error) {
	if len(query) == 0 {
		return nil, errors.New("hnsw: query vector is required")
	}
	if topK <= 0 {
		return nil, nil
	}
	var allowed map[string]struct{}
	if len(filterBookIDs) > 0 {
		allowed = make(map[string]struct{}, len(filterBookIDs))
		for _, id := range filterBookIDs {
			if id != "" {
				allowed[id] = struct{}{}
			}
		}
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	if len(s.vecs) > 0 && s.dim > 0 && len(query) != s.dim {
		return nil, fmt.Errorf("hnsw: query dimension %d does not match index dimension %d", len(query), s.dim)
	}
	type scored struct {
		id    string
		score float64
		meta  map[string]string
	}
	var results []scored
	for id, vec := range s.vecs {
		m := s.meta[id]
		if allowed != nil {
			if _, ok := allowed[m["book_id"]]; !ok {
				continue
			}
		}
		results = append(results, scored{
			id:    id,
			score: cosineSimilarity(query, vec),
			meta:  m,
		})
	}
	sort.Slice(results, func(i, j int) bool {
		if results[i].score == results[j].score {
			return results[i].id < results[j].id
		}
		return results[i].score > results[j].score
	})
	if len(results) > topK {
		results = results[:topK]
	}

	hits := make([]storage.SearchHit, 0, len(results))
	for _, r := range results {
		kind := r.meta["kind"]
		if kind == "" {
			kind = "section"
		}
		var secPath []string
		if sp := r.meta["section_path"]; sp != "" {
			secPath = strings.Split(sp, " / ")
		}
		hits = append(hits, storage.SearchHit{
			DocID:       r.id,
			Kind:        kind,
			BookID:      r.meta["book_id"],
			BookTitle:   r.meta["book_title"],
			SectionID:   firstNonEmpty(r.meta["section_id"], r.id),
			BlockID:     r.meta["block_id"],
			PageLabel:   r.meta["page_label"],
			SectionPath: secPath,
			Snippet:     r.meta["snippet"],
			Score:       r.score,
			Source:      "semantic",
		})
	}
	return hits, nil
}

func writeBytesAtomicWin(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

func (s *Store) Save() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	saved := make(map[string]persistedRecord, len(s.vecs))
	for id, vec := range s.vecs {
		saved[id] = persistedRecord{Vec: vec, Meta: s.meta[id]}
	}
	prov := s.prov
	dim := s.dim
	if dim == 0 {
		dim = prov.Dim
	}
	data, err := json.Marshal(saved)
	if err != nil {
		return err
	}
	if err := writeBytesAtomicWin(s.path, data); err != nil {
		return err
	}
	var spaceHash string
	if prov != (storage.VectorSpaceMeta{}) {
		provBytes, err := json.Marshal(prov)
		if err != nil {
			return err
		}
		spaceHash = sha256Hex(provBytes)
		if err := writeBytesAtomicWin(spacePath(s.path), provBytes); err != nil {
			return err
		}
	} else if err := os.Remove(spacePath(s.path)); err != nil && !os.IsNotExist(err) {
		return err
	}
	s.generation++
	mfBytes, err := json.Marshal(storeManifest{
		Generation:  s.generation,
		Count:       len(s.vecs),
		Dim:         dim,
		IDsSHA256:   hashVecIDs(s.vecs),
		DataSHA256:  sha256Hex(data),
		SpaceSHA256: spaceHash,
		Provenance:  prov,
	})
	if err != nil {
		return err
	}
	return writeBytesAtomicWin(manifestPath(s.path), mfBytes)
}

func (s *Store) Close() error { return nil }

func cosineSimilarity(a, b []float32) float64 {
	if len(a) != len(b) || len(a) == 0 {
		return 0
	}
	var dot, na, nb float64
	for i := range a {
		fa, fb := float64(a[i]), float64(b[i])
		dot += fa * fb
		na += fa * fa
		nb += fb * fb
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / (math.Sqrt(na) * math.Sqrt(nb))
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
