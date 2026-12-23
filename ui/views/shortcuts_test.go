package views

import (
	"testing"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
)

func TestFormatChordForOS(t *testing.T) {
	cmdK := keymap.Chord{Modifiers: gfx.ModifierMeta, Char: 'k'}
	ctrlK := keymap.Chord{Modifiers: gfx.ModifierControl, Char: 'k'}
	cmdShiftI := keymap.Chord{Modifiers: gfx.ModifierMeta | gfx.ModifierShift, Char: 'i'}
	ctrlShiftI := keymap.Chord{Modifiers: gfx.ModifierControl | gfx.ModifierShift, Char: 'i'}
	ctrlTab := keymap.Chord{Modifiers: gfx.ModifierControl, Key: gfx.KeyTab}

	if got := FormatChordForOS(cmdK, true); got != "⌘K" {
		t.Fatalf("macOS Cmd+K = %q, want ⌘K", got)
	}
	if got := FormatChordForOS(ctrlK, false); got != "Ctrl+K" {
		t.Fatalf("Win/Linux Ctrl+K = %q, want Ctrl+K", got)
	}
	if got := FormatChordForOS(cmdShiftI, true); got != "⇧⌘I" {
		t.Fatalf("macOS Cmd+Shift+I = %q, want ⇧⌘I", got)
	}
	if got := FormatChordForOS(ctrlShiftI, false); got != "Ctrl+Shift+I" {
		t.Fatalf("Win/Linux Ctrl+Shift+I = %q, want Ctrl+Shift+I", got)
	}
	if got := FormatChordForOS(ctrlTab, true); got != "⌃Tab" {
		t.Fatalf("macOS Ctrl+Tab = %q, want ⌃Tab", got)
	}
	if got := FormatChordForOS(ctrlTab, false); got != "Ctrl+Tab" {
		t.Fatalf("Win/Linux Ctrl+Tab = %q, want Ctrl+Tab", got)
	}
}

func TestShortcutRegistryComplete(t *testing.T) {
	specs := AllShortcuts()
	if len(specs) < 10 {
		t.Fatalf("expected full shortcut registry, got %d", len(specs))
	}
	for _, s := range specs {
		if !s.Chord.Valid() {
			t.Fatalf("invalid chord for %s", s.Label)
		}
		if ShortcutHint(s.Action) == "" {
			t.Fatalf("empty hint for %s", s.Label)
		}
	}
	for _, action := range []ShortcutAction{
		ActionNavBack, ActionNavForward, ActionReaderFind,
		ActionReaderPrevChapter, ActionReaderNextChapter, ActionSaveWiki, ActionSendThread,
	} {
		if FormatChordForOS(ShortcutChord(action), true) == "" || FormatChordForOS(ShortcutChord(action), false) == "" {
			t.Fatalf("missing OS formatting for shortcut action %v", action)
		}
	}
}
