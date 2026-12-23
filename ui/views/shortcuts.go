package views

import (
	"runtime"
	"strings"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
)

// ShortcutAction identifies a global Ardea Desktop keyboard shortcut.
type ShortcutAction uint8

const (
	ActionCommandPalette ShortcutAction = iota + 1
	ActionNewThread
	ActionCloseTab
	ActionSettings
	ActionToggleSidebar
	ActionToggleInspector
	ActionNextTab
	ActionPrevTab
	ActionTabLibrary
	ActionTabWiki
	ActionTabMap
	ActionTabOutputs
	ActionTabHealth
	ActionNavBack
	ActionNavForward
	ActionReaderFind
	ActionReaderPrevChapter
	ActionReaderNextChapter
	ActionSaveWiki
	ActionSendThread
)

// ShortcutSpec describes one cross-platform shortcut action for menus, tooltips,
// and the Settings keyboard reference.
type ShortcutSpec struct {
	Action ShortcutAction
	Label  string
	Chord  keymap.Chord
}

var shortcutSpecs = []ShortcutSpec{
	{ActionCommandPalette, "命令面板", keymap.Chord{Modifiers: keymap.Primary, Char: 'k'}},
	{ActionNewThread, "新建问答", keymap.Chord{Modifiers: keymap.Primary, Char: 'n'}},
	{ActionCloseTab, "关闭当前标签页", keymap.Chord{Modifiers: keymap.Primary, Char: 'w'}},
	{ActionSettings, "偏好设置", keymap.Chord{Modifiers: keymap.Primary, Char: ','}},
	{ActionToggleSidebar, "展开 / 收起侧栏", keymap.Chord{Modifiers: keymap.Primary, Char: 'b'}},
	{ActionToggleInspector, "伴读检视器", keymap.Chord{Modifiers: keymap.Primary | gfx.ModifierShift, Char: 'i'}},
	{ActionNextTab, "下一个标签页", keymap.Chord{Modifiers: gfx.ModifierControl, Key: gfx.KeyTab}},
	{ActionPrevTab, "上一个标签页", keymap.Chord{Modifiers: gfx.ModifierControl | gfx.ModifierShift, Key: gfx.KeyTab}},
	{ActionTabLibrary, "切换到「书库」", keymap.Chord{Modifiers: keymap.Primary, Char: '1'}},
	{ActionTabWiki, "切换到「Wiki」", keymap.Chord{Modifiers: keymap.Primary, Char: '2'}},
	{ActionTabMap, "切换到「知识地图」", keymap.Chord{Modifiers: keymap.Primary, Char: '3'}},
	{ActionTabOutputs, "切换到「产出」", keymap.Chord{Modifiers: keymap.Primary, Char: '4'}},
	{ActionTabHealth, "切换到「校对与维护」", keymap.Chord{Modifiers: keymap.Primary, Char: '5'}},
	{ActionNavBack, "后退", keymap.Chord{Modifiers: keymap.Primary, Char: '['}},
	{ActionNavForward, "前进", keymap.Chord{Modifiers: keymap.Primary, Char: ']'}},
	{ActionReaderFind, "精读器章节内查找", keymap.Chord{Modifiers: keymap.Primary, Char: 'f'}},
	{ActionReaderPrevChapter, "精读器上一章", keymap.Chord{Modifiers: gfx.ModifierAlt, Key: gfx.KeyUp}},
	{ActionReaderNextChapter, "精读器下一章", keymap.Chord{Modifiers: gfx.ModifierAlt, Key: gfx.KeyDown}},
	{ActionSaveWiki, "保存 Wiki 编辑", keymap.Chord{Modifiers: keymap.Primary, Char: 's'}},
	{ActionSendThread, "发送问答", keymap.Chord{Modifiers: keymap.Primary, Key: gfx.KeyEnter}},
}

// AllShortcuts returns the ordered list of global shortcuts.
func AllShortcuts() []ShortcutSpec {
	out := make([]ShortcutSpec, len(shortcutSpecs))
	copy(out, shortcutSpecs)
	return out
}

// ShortcutChord returns the platform-appropriate keymap.Chord for action.
func ShortcutChord(action ShortcutAction) keymap.Chord {
	for _, s := range shortcutSpecs {
		if s.Action == action {
			return s.Chord
		}
	}
	return keymap.Chord{}
}

// ShortcutHint returns the user-facing shortcut string for the current OS
// (e.g. "⌘K" on macOS, "Ctrl+K" on Windows/Linux).
func ShortcutHint(action ShortcutAction) string {
	return FormatChord(ShortcutChord(action))
}

// FormatChord formats a keymap.Chord using the current OS conventions.
func FormatChord(chord keymap.Chord) string {
	return FormatChordForOS(chord, runtime.GOOS == "darwin")
}

// FormatChordForOS formats chord using macOS symbols when isDarwin is true,
// or Windows/Linux "+" separated labels otherwise.
func FormatChordForOS(chord keymap.Chord, isDarwin bool) string {
	if !chord.Valid() {
		return ""
	}
	var caps [6]string
	raw := chord.Keycaps(caps[:0])
	if len(raw) == 0 {
		return ""
	}

	var parts []string
	if chord.Modifiers&gfx.ModifierControl != 0 {
		if isDarwin {
			parts = append(parts, "⌃")
		} else {
			parts = append(parts, "Ctrl")
		}
	}
	if chord.Modifiers&gfx.ModifierAlt != 0 {
		if isDarwin {
			parts = append(parts, "⌥")
		} else {
			parts = append(parts, "Alt")
		}
	}
	if chord.Modifiers&gfx.ModifierShift != 0 {
		if isDarwin {
			parts = append(parts, "⇧")
		} else {
			parts = append(parts, "Shift")
		}
	}
	if chord.Modifiers&gfx.ModifierMeta != 0 {
		if isDarwin {
			parts = append(parts, "⌘")
		} else {
			parts = append(parts, "Win")
		}
	}
	// Keycap is always the trailing element produced by keymap.Chord.Keycaps.
	parts = append(parts, raw[len(raw)-1])

	if isDarwin {
		return strings.Join(parts, "")
	}
	return strings.Join(parts, "+")
}
