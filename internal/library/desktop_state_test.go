package library_test

import (
	"path/filepath"
	"testing"

	"github.com/Lan-zk/ardea/internal/library"
)

func TestResolveDesktopLibrary(t *testing.T) {
	tmp := t.TempDir()
	statePath := filepath.Join(tmp, "desktop.json")
	devLib := filepath.Join(tmp, "dev-lib")
	if _, err := library.Init(devLib); err != nil {
		t.Fatal(err)
	}

	// Falls back to defaultDevDir when flag is empty and no state exists.
	got, err := library.ResolveDesktopLibrary("", devLib, statePath)
	if err != nil {
		t.Fatalf("ResolveDesktopLibrary dev: %v", err)
	}
	if got != devLib {
		t.Fatalf("want %s, got %s", devLib, got)
	}

	// Explicit flagDir initializes a new library and updates LastLibrary.
	customLib := filepath.Join(tmp, "custom-lib")
	got2, err := library.ResolveDesktopLibrary(customLib, devLib, statePath)
	if err != nil {
		t.Fatalf("ResolveDesktopLibrary custom: %v", err)
	}
	if got2 != customLib {
		t.Fatalf("want %s, got %s", customLib, got2)
	}

	// Next launch with empty flag opens LastLibrary (customLib).
	got3, err := library.ResolveDesktopLibrary("", devLib, statePath)
	if err != nil {
		t.Fatalf("ResolveDesktopLibrary remembered: %v", err)
	}
	if got3 != customLib {
		t.Fatalf("want remembered %s, got %s", customLib, got3)
	}
}
