// Package embeddings stores immutable, checksummed little-endian vector shards.
package embeddings

import (
	"bufio"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/Lan-zk/ardea/internal/storage"
)

const (
	magic      = "ARDEAVEC"
	version    = 1
	headerSize = len(magic) + 4 + 4 + 8
)

type Row struct {
	RowIndex   int               `json:"row_index"`
	RowID      string            `json:"row_id"`
	BookID     string            `json:"book_id"`
	RevisionID string            `json:"revision_id"`
	SectionID  string            `json:"section_id"`
	BlockIDs   []string          `json:"block_ids"`
	RangeStart int               `json:"range_start"`
	RangeEnd   int               `json:"range_end"`
	InputHash  string            `json:"input_hash"`
	Meta       map[string]string `json:"meta,omitempty"`
}

type Manifest struct {
	SortedIDs     bool                    `json:"sorted_ids,omitempty"`
	FormatVersion uint32                  `json:"format_version"`
	Generation    string                  `json:"generation"`
	BookID        string                  `json:"book_id"`
	RevisionID    string                  `json:"revision_id"`
	Kind          string                  `json:"kind"`
	SpaceID       string                  `json:"space_id"`
	SpaceMeta     storage.VectorSpaceMeta `json:"space_meta"`
	Dim           int                     `json:"dim"`
	Count         int                     `json:"count"`
	VectorsSHA256 string                  `json:"vectors_sha256"`
	RowsSHA256    string                  `json:"rows_sha256"`
	CreatedAt     time.Time               `json:"created_at"`
}

func (m Manifest) validate() error {
	if m.FormatVersion != version || m.Count < 0 || m.Dim < 0 || int64(m.Dim) > math.MaxUint32 || (m.Count > 0 && m.Dim == 0) || m.SpaceMeta.Dim != m.Dim || (m.Dim > 0 && int64(m.Count) > (math.MaxInt64-int64(headerSize))/4/int64(m.Dim)) {
		return errors.New("invalid shard format, count or dimension")
	}
	return nil
}

func (m Manifest) header() []byte {
	b := binary.LittleEndian.AppendUint32([]byte(magic), version)
	b = binary.LittleEndian.AppendUint32(b, uint32(m.Dim))
	return binary.LittleEndian.AppendUint64(b, uint64(m.Count))
}

func (m Manifest) checkRow(r Row, i int, seen map[string]bool) error {
	if r.RowIndex != i || r.RowID == "" || seen[r.RowID] || (m.BookID != "" && r.BookID != m.BookID) || (m.RevisionID != "" && r.RevisionID != m.RevisionID) || r.RangeStart < 0 || r.RangeEnd < r.RangeStart {
		return fmt.Errorf("invalid or duplicate row %q at %d", r.RowID, i)
	}
	if seen != nil {
		seen[r.RowID] = true
	}
	return nil
}

func norm(v []float32) (float64, error) {
	var sum float64
	for _, f := range v {
		sum += float64(f) * float64(f)
	}
	if sum == 0 || math.IsNaN(sum) || math.IsInf(sum, 0) {
		return 0, errors.New("zero norm or non-finite vector")
	}
	return math.Sqrt(sum), nil
}

func ValidateVector(v []float32, dim int) error {
	if len(v) != dim {
		return fmt.Errorf("vector dimension %d, expected %d", len(v), dim)
	}
	_, err := norm(v)
	return err
}

func SyncDir(dir string) error {
	// Go cannot FlushFileBuffers on a directory handle.
	if runtime.GOOS == "windows" {
		return nil
	}
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

// Sync each new directory entry before a manifest can refer to its children.
func makeDurableDir(dir string) error {
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		return err
	}
	parent := filepath.Dir(dir)
	if parent == dir {
		return os.ErrNotExist
	}
	if err := makeDurableDir(parent); err != nil {
		return err
	}
	if err := os.Mkdir(dir, 0755); err != nil && !os.IsExist(err) {
		return err
	}
	return SyncDir(parent)
}

func writeFile(path string, write func(io.Writer) error) (string, error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	w := bufio.NewWriter(io.MultiWriter(f, h))
	if err = write(w); err == nil {
		err = w.Flush()
	}
	if err == nil {
		err = f.Sync()
	}
	return hex.EncodeToString(h.Sum(nil)), errors.Join(err, f.Close())
}

// WriteShardAtomic publishes a new directory. The caller commits its generation
// only after all shards have been published and verified.
func WriteShardAtomic(dir string, m Manifest, rows []Row, vectors [][]float32) error {
	if len(rows) != len(vectors) || (m.Count != 0 && m.Count != len(rows)) {
		return errors.New("row count mismatch")
	}
	if m.FormatVersion != 0 && m.FormatVersion != version {
		return errors.New("unsupported shard version")
	}
	m.FormatVersion, m.Count, m.CreatedAt = version, len(rows), time.Now().UTC()
	if m.SpaceMeta.Dim == 0 {
		m.SpaceMeta.Dim = m.Dim
	}
	if err := m.validate(); err != nil {
		return err
	}
	parent := filepath.Dir(dir)
	if err := makeDurableDir(parent); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(parent, ".shard-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	m.RowsSHA256, err = writeFile(filepath.Join(tmp, "rows.jsonl"), func(w io.Writer) error {
		enc := json.NewEncoder(w)
		seen := make(map[string]bool, len(rows))
		m.SortedIDs = true
		for i, r := range rows {
			if i > 0 && rows[i-1].RowID >= r.RowID {
				m.SortedIDs = false
			}
			if err := m.checkRow(r, i, seen); err != nil {
				return err
			}
			if err := enc.Encode(r); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	m.VectorsSHA256, err = writeFile(filepath.Join(tmp, "vectors.bin"), func(w io.Writer) error {
		if _, err := w.Write(m.header()); err != nil {
			return err
		}
		var buf []byte
		for _, v := range vectors {
			if err := ValidateVector(v, m.Dim); err != nil {
				return err
			}
			buf = buf[:0]
			for _, x := range v {
				buf = binary.LittleEndian.AppendUint32(buf, math.Float32bits(x))
			}
			if _, err := w.Write(buf); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if _, err = writeFile(filepath.Join(tmp, "manifest.json"), func(w io.Writer) error { return json.NewEncoder(w).Encode(m) }); err != nil {
		return err
	}
	if err = SyncDir(tmp); err != nil {
		return err
	}
	if err = os.Rename(tmp, dir); err != nil {
		return err
	}
	return SyncDir(parent)
}

func ReadManifest(dir string) (Manifest, error) {
	var m Manifest
	data, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return m, err
	}
	if err = json.Unmarshal(data, &m); err != nil {
		return m, err
	}
	return m, m.validate()
}

// Stream reuses the vector buffer. Visitors must copy retained vectors and
// discard staged results on error, since digests are checked at EOF.
func Stream(dir string, m Manifest, visit func(Row, []float32) error) error {
	if err := m.validate(); err != nil {
		return err
	}
	vf, err := os.Open(filepath.Join(dir, "vectors.bin"))
	if err != nil {
		return err
	}
	defer vf.Close()
	stat, err := vf.Stat()
	if err != nil {
		return err
	}
	if stat.Size() != int64(headerSize)+int64(m.Count)*int64(m.Dim)*4 {
		return errors.New("invalid vectors.bin length")
	}
	rf, err := os.Open(filepath.Join(dir, "rows.jsonl"))
	if err != nil {
		return err
	}
	defer rf.Close()
	vh, rh := sha256.New(), sha256.New()
	vr := bufio.NewReader(io.TeeReader(vf, vh))
	rr := bufio.NewReader(io.TeeReader(rf, rh))
	var hdr [headerSize]byte
	if _, err = io.ReadFull(vr, hdr[:]); err != nil || string(hdr[:]) != string(m.header()) {
		return errors.New("invalid vectors.bin header")
	}
	// Sorted cache shards need just the previous ID to reject duplicates.
	var seen map[string]bool
	var previous string
	if !m.SortedIDs {
		seen = map[string]bool{}
	}
	var vec []float32
	var packed []byte
	if m.Count > 0 {
		vec = make([]float32, m.Dim)
		packed = make([]byte, 4*m.Dim)
	}
	for i := 0; i < m.Count; i++ {
		line, err := rr.ReadBytes('\n')
		if err != nil {
			return fmt.Errorf("read row %d: %w", i, err)
		}
		var r Row
		if err = json.Unmarshal(line, &r); err != nil {
			return err
		}
		if m.SortedIDs && r.RowID <= previous {
			return errors.New("duplicate or unsorted row id")
		}
		previous = r.RowID
		if err = m.checkRow(r, i, seen); err != nil {
			return err
		}
		if _, err = io.ReadFull(vr, packed); err != nil {
			return err
		}
		for j := range vec {
			vec[j] = math.Float32frombits(binary.LittleEndian.Uint32(packed[4*j:]))
		}
		if _, err = norm(vec); err != nil {
			return err
		}
		if visit != nil {
			if err = visit(r, vec); err != nil {
				return err
			}
		}
	}
	if _, err = rr.ReadByte(); err != io.EOF {
		return errors.New("invalid rows.jsonl length")
	}
	if hex.EncodeToString(vh.Sum(nil)) != m.VectorsSHA256 || hex.EncodeToString(rh.Sum(nil)) != m.RowsSHA256 {
		return errors.New("embedding shard checksum mismatch")
	}
	return nil
}
