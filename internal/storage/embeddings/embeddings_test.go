package embeddings

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestShardAndScan(t *testing.T) {
	root := t.TempDir()
	e := ExpectedShardEntry{BookID: "b", RevisionID: "r", Kind: "section", SpaceID: "s", Generation: "g", ExpectedCount: 4, InputHash: "h"}
	b, _ := json.Marshal(Expected{Generation: "g", Entries: map[string]ExpectedShardEntry{e.Key(): e}})
	if err := os.WriteFile(filepath.Join(root, "expected.json"), b, 0600); err != nil {
		t.Fatal(err)
	}
	exp, err := ReadExpected(root)
	if err != nil {
		t.Fatal(err)
	}
	e = exp.Entries[e.Key()]
	dir, m, err := e.Open(root)
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	m = Manifest{BookID: "b", RevisionID: "r", Kind: "section", SpaceID: "s", Generation: "g", Dim: 2}
	rows := make([]Row, 4)
	vectors := [][]float32{{1, 0}, {-1, 1}, {2, 0}, {1, 0}}
	for i, id := range []string{"z", "x", "b", "a"} {
		rows[i] = Row{RowIndex: i, RowID: id, BookID: "b", RevisionID: "r"}
	}
	if err = WriteShardAtomic(dir, m, rows, vectors); err != nil {
		t.Fatal(err)
	}
	_, m, err = e.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	if err = Stream(dir, m, func(r Row, v []float32) error {
		if !slices.Equal(vectors[r.RowIndex], v) || r.RowID != rows[r.RowIndex].RowID {
			t.Fatal(r, v)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	hits, err := ExactTopKScan(dir, []float32{1, 0}, 2, []string{"b"})
	if err != nil || len(hits) != 2 || hits[0].Row.RowID != "a" || hits[1].Row.RowID != "b" {
		t.Fatal(hits, err)
	}
	if out, err := ExactTopKScan(dir, []float32{1, 0}, 1, []string{"c"}); err != nil || len(out) != 0 {
		t.Fatal(out, err)
	}
	p := filepath.Join(dir, "vectors.bin")
	raw, _ := os.ReadFile(p)
	raw[headerSize] ^= 1
	if err = os.WriteFile(p, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err = Stream(dir, m, nil); err == nil {
		t.Fatal("accepted bad digest")
	}
	if err = os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if _, _, err = e.Open(root); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}

func TestRejectBadRows(t *testing.T) {
	for _, v := range [][]float32{{0, 0}, {1}, {1, float32(math.NaN())}, {float32(math.Inf(-1)), 1}} {
		if err := WriteShardAtomic(filepath.Join(t.TempDir(), "s"), Manifest{Dim: 2}, []Row{{RowID: "x"}}, [][]float32{v}); err == nil {
			t.Fatal(v)
		}
	}
	if err := WriteShardAtomic(filepath.Join(t.TempDir(), "s"), Manifest{Dim: 1}, []Row{{RowID: "x"}, {RowID: "x", RowIndex: 1}}, [][]float32{{1}, {2}}); err == nil {
		t.Fatal("duplicate id")
	}
}
