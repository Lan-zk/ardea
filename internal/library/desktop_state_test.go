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

func TestSaveDesktopPrefsPreservesLibrary(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "desktop.json")
	libDir := filepath.Join(dir, "my-lib")
	if _, err := library.Init(libDir); err != nil {
		t.Fatalf("Init: %v", err)
	}
	if err := library.SaveDesktopState(statePath, libDir); err != nil {
		t.Fatalf("SaveDesktopState: %v", err)
	}
	if err := library.SaveDesktopPrefs(statePath, func(ds *library.DesktopState) {
		ds.DarkMode = true
		ds.Density = "compact"
		ds.FontSize = 14
		ds.LibraryViewMode = "list"
	}); err != nil {
		t.Fatalf("SaveDesktopPrefs: %v", err)
	}

	got, err := library.LoadDesktopState(statePath)
	if err != nil {
		t.Fatalf("LoadDesktopState: %v", err)
	}
	absLib, _ := filepath.Abs(libDir)
	if got.LastLibrary != absLib {
		t.Fatalf("LastLibrary = %q, want %q", got.LastLibrary, absLib)
	}
	if !got.DarkMode || got.Density != "compact" || got.FontSize != 14 || got.LibraryViewMode != "list" {
		t.Fatalf("unexpected prefs: %+v", got)
	}
}

func TestNormalizeUpdateSource(t *testing.T) {
	for raw, want := range map[string]string{
		"":        "auto",
		"auto":    "auto",
		"CNB":     "cnb",
		" cnb ":   "cnb",
		"GitHub":  "github",
		"unknown": "auto",
	} {
		if got := library.NormalizeUpdateSource(raw); got != want {
			t.Errorf("NormalizeUpdateSource(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestEffectiveAutoCheckUpdates(t *testing.T) {
	if !(library.DesktopState{}).EffectiveAutoCheckUpdates() {
		t.Fatal("default nil AutoCheckUpdates should enable checks")
	}
	off := false
	on := true
	if (library.DesktopState{AutoCheckUpdates: &off}).EffectiveAutoCheckUpdates() {
		t.Fatal("explicit false should disable checks")
	}
	if !(library.DesktopState{AutoCheckUpdates: &on}).EffectiveAutoCheckUpdates() {
		t.Fatal("explicit true should enable checks")
	}
}

func TestSaveDesktopPrefsPreservesUpdateSettings(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "desktop.json")
	if err := library.SaveDesktopPrefs(statePath, func(ds *library.DesktopState) {
		ds.UpdateSource = "cnb"
		off := false
		ds.AutoCheckUpdates = &off
		ds.SkippedUpdateVersion = "0.2.0"
	}); err != nil {
		t.Fatalf("SaveDesktopPrefs: %v", err)
	}
	got, err := library.LoadDesktopState(statePath)
	if err != nil {
		t.Fatalf("LoadDesktopState: %v", err)
	}
	if got.UpdateSource != "cnb" || got.EffectiveAutoCheckUpdates() || got.SkippedUpdateVersion != "0.2.0" {
		t.Fatalf("unexpected update prefs: %+v", got)
	}
}
