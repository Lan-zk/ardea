//go:build dev

package buildinfo

import "testing"

func TestDevBuildInfo(t *testing.T) {
	if !Development || ProductName != "Ardea Dev" || DockBadge != "DEV" {
		t.Fatalf("unexpected dev buildinfo: dev=%v name=%q badge=%q", Development, ProductName, DockBadge)
	}
}
