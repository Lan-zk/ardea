//go:build !dev

package buildinfo

import "testing"

func TestReleaseBuildInfo(t *testing.T) {
	if Development || ProductName != "Ardea" || DockBadge != "" {
		t.Fatalf("unexpected release buildinfo: dev=%v name=%q badge=%q", Development, ProductName, DockBadge)
	}
}
