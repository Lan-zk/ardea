package library

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// ReadingPosition records the last section and passage index read in a book.
type ReadingPosition struct {
	SectionID string `json:"section_id,omitempty"`
	Seq       int    `json:"seq,omitempty"`
}

// DesktopState remembers the last opened library and UI preferences across Ardea Desktop launches.
type DesktopState struct {
	LastLibrary     string                     `json:"last_library"`
	RecentLibraries []string                   `json:"recent_libraries,omitempty"`
	DarkMode        bool                       `json:"dark_mode,omitempty"`
	Density         string                     `json:"density,omitempty"`
	FontSize        float32                    `json:"font_size,omitempty"`
	LibraryViewMode string                     `json:"library_view_mode,omitempty"`
	UIFont          string                     `json:"ui_font,omitempty"`
	ReadingFont     string                     `json:"reading_font,omitempty"`
	MonoFont        string                     `json:"mono_font,omitempty"`
	LibrarySort     string                     `json:"library_sort,omitempty"`
	BookReadingPos  map[string]ReadingPosition `json:"book_reading_pos,omitempty"`

	UpdateSource         string `json:"update_source,omitempty"` // "auto" | "cnb" | "github"
	AutoCheckUpdates     *bool  `json:"auto_check_updates,omitempty"`
	SkippedUpdateVersion string `json:"skipped_update_version,omitempty"`
}

// NormalizeUpdateSource maps a persisted update source to "auto" | "cnb" | "github".
func NormalizeUpdateSource(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "cnb":
		return "cnb"
	case "github":
		return "github"
	default:
		return "auto"
	}
}

// EffectiveAutoCheckUpdates reports whether startup update checks are enabled (default true).
func (d DesktopState) EffectiveAutoCheckUpdates() bool {
	if d.AutoCheckUpdates == nil {
		return true
	}
	return *d.AutoCheckUpdates
}

// DefaultDesktopStatePath returns ~/.config/ardea/desktop.json.
func DefaultDesktopStatePath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "ardea", "desktop.json"), nil
}

// LoadDesktopState reads the persisted desktop state (returning an empty struct if missing).
func LoadDesktopState(path string) (DesktopState, error) {
	var st DesktopState
	if strings.TrimSpace(path) == "" {
		p, err := DefaultDesktopStatePath()
		if err != nil {
			return st, err
		}
		path = p
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return st, nil
		}
		return st, err
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return st, nil
	}
	err = json.Unmarshal(raw, &st)
	return st, err
}

// SaveDesktopState records dir as the active library and persists desktop.json atomically.
func SaveDesktopState(path, activeLibDir string) error {
	return SaveDesktopPrefs(path, func(st *DesktopState) {
		if activeLibDir == "" {
			return
		}
		if abs, err := filepath.Abs(activeLibDir); err == nil {
			activeLibDir = abs
		}
		st.LastLibrary = activeLibDir
		next := []string{activeLibDir}
		for _, r := range st.RecentLibraries {
			if r != "" && r != activeLibDir {
				next = append(next, r)
			}
			if len(next) >= 8 {
				break
			}
		}
		st.RecentLibraries = next
	})
}

// SaveDesktopPrefs loads desktop.json, applies update, and writes it atomically.
func SaveDesktopPrefs(path string, update func(*DesktopState)) error {
	if strings.TrimSpace(path) == "" {
		p, err := DefaultDesktopStatePath()
		if err != nil {
			return err
		}
		path = p
	}
	st, _ := LoadDesktopState(path)
	if update != nil {
		update(&st)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func isValidLibrary(dir string) bool {
	if strings.TrimSpace(dir) == "" {
		return false
	}
	_, err := os.Stat(filepath.Join(dir, "ardea.toml"))
	return err == nil
}

// ResolveDesktopLibrary determines which library Ardea Desktop should open on startup:
// 1. Explicit flagDir (initialized if empty)
// 2. Last opened library from desktop.json
// 3. Bundled dev library (defaultDevDir, e.g. repo's test-lib)
// 4. Auto-initialized ~/Documents/Ardea Library
func ResolveDesktopLibrary(flagDir, defaultDevDir, statePath string) (string, error) {
	if strings.TrimSpace(flagDir) != "" {
		abs, err := filepath.Abs(flagDir)
		if err != nil {
			return "", err
		}
		if !isValidLibrary(abs) {
			if _, err := Init(abs); err != nil {
				return "", err
			}
		}
		_ = SaveDesktopState(statePath, abs)
		return abs, nil
	}

	if st, err := LoadDesktopState(statePath); err == nil && isValidLibrary(st.LastLibrary) {
		return st.LastLibrary, nil
	}

	if isValidLibrary(defaultDevDir) {
		abs, err := filepath.Abs(defaultDevDir)
		if err == nil {
			_ = SaveDesktopState(statePath, abs)
			return abs, nil
		}
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	fallback := filepath.Join(home, "Documents", "Ardea Library")
	if !isValidLibrary(fallback) {
		if _, err := Init(fallback); err != nil {
			return "", err
		}
	}
	_ = SaveDesktopState(statePath, fallback)
	return fallback, nil
}
