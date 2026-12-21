package views

import (
	"testing"
	"time"
)

func TestSortBooks(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	t1 := time.Date(2026, 2, 1, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)

	books := []BookCard{
		{ID: "b2", Title: "B Book", Author: "Zed", Sections: 5, WikiCount: 20, CreatedAt: t1},
		{ID: "b1", Title: "A Book", Author: "Amy", Sections: 12, WikiCount: 3, CreatedAt: t0},
		{ID: "b3", Title: "C Book", Author: "Bob", Sections: 8, WikiCount: 10, CreatedAt: t2},
	}

	gotDesc := SortBooks(books, "imported_desc")
	if gotDesc[0].ID != "b3" || gotDesc[1].ID != "b2" || gotDesc[2].ID != "b1" {
		t.Fatalf("imported_desc order mismatch: %+v", gotDesc)
	}

	gotAsc := SortBooks(books, "imported_asc")
	if gotAsc[0].ID != "b1" || gotAsc[1].ID != "b2" || gotAsc[2].ID != "b3" {
		t.Fatalf("imported_asc order mismatch: %+v", gotAsc)
	}

	gotTitle := SortBooks(books, "title_asc")
	if gotTitle[0].ID != "b1" || gotTitle[1].ID != "b2" || gotTitle[2].ID != "b3" {
		t.Fatalf("title_asc order mismatch: %+v", gotTitle)
	}

	gotSec := SortBooks(books, "sections_desc")
	if gotSec[0].ID != "b1" || gotSec[1].ID != "b3" || gotSec[2].ID != "b2" {
		t.Fatalf("sections_desc order mismatch: %+v", gotSec)
	}

	gotAnc := SortBooks(books, "anchors_desc")
	if gotAnc[0].ID != "b2" || gotAnc[1].ID != "b3" || gotAnc[2].ID != "b1" {
		t.Fatalf("anchors_desc order mismatch: %+v", gotAnc)
	}
}

func TestFormatBookTitle(t *testing.T) {
	if got := FormatBookTitle("论自由"); got != "《论自由》" {
		t.Fatalf("expected wrapped title, got %q", got)
	}
	if got := FormatBookTitle("《诸神的面具》提姆·凯乐"); got != "《诸神的面具》提姆·凯乐" {
		t.Fatalf("expected no double brackets, got %q", got)
	}
}
