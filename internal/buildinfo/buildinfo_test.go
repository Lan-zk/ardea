package buildinfo

import "testing"

func TestBuildInfoConstants(t *testing.T) {
	if ProductName == "" || DataName == "" {
		t.Fatalf("expected non-empty ProductName and DataName, got %q / %q", ProductName, DataName)
	}
}
