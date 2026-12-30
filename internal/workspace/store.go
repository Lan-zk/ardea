// Package workspace persists user-owned Ardea assets (annotations, outputs, threads)
// as per-object JSON files outside the rebuildable .ardea/ cache directory.
package workspace

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/model"
)

const (
	workspaceDirName       = "workspace"
	annotationsDirName     = "annotations"
	outputsDirName         = "outputs"
	threadsDirName         = "threads"
	migrationBackupDirName = ".migration-backup"
	migrationMarkerName    = ".migrated.json"
	migrationMarkerVersion = 1

	AnnotationScopeBook    = "book"
	AnnotationScopeSection = "section"
	AnnotationScopeAnchor  = "anchor"
)

// AnnotationOriginal snapshots the selected passage when a note was created.
type AnnotationOriginal struct {
	RevisionID  string   `json:"revision_id,omitempty"`
	Quote       string   `json:"quote"`
	SectionPath []string `json:"section_path,omitempty"`
	PageLabel   string   `json:"page_label,omitempty"`
}

// Annotation represents a user reading note anchored to a book passage.
type Annotation struct {
	ID            string              `json:"id"`
	BookID        string              `json:"book_id"`
	Scope         string              `json:"scope"`
	SectionID     string              `json:"section_id,omitempty"`
	ParagraphIdx  int                 `json:"paragraph_idx,omitempty"`
	Quote         string              `json:"quote,omitempty"`
	Note          string              `json:"note"`
	Tags          []string            `json:"tags,omitempty"`
	CreatedAt     string              `json:"created_at"`
	UpdatedAt     string              `json:"updated_at,omitempty"`
	Original      *AnnotationOriginal `json:"original,omitempty"`
	Anchor        *model.Anchor       `json:"anchor,omitempty"`
	SourceRemoved bool                `json:"source_removed,omitempty"`
}

// OutputSlide represents a single slide in a PPT-style deck artifact.
type OutputSlide struct {
	Title   string   `json:"title"`
	Bullets []string `json:"bullets"`
	Notes   string   `json:"notes,omitempty"`
	Cites   []string `json:"cites,omitempty"`
}

// OutlineRow represents a structured comparison row in an outline artifact.
type OutlineRow struct {
	Section string `json:"section"`
	Claim   string `json:"claim"`
	Support string `json:"support"`
	Source  string `json:"source"`
}

// QueryRef is a workspace-private, self-contained verbatim citation minted for
// ordinary Q&A or the Evidence Pinboard without mutating shared build/anchors/.
type QueryRef struct {
	QRefID      string   `json:"qref_id"`
	BookID      string   `json:"book_id"`
	RevisionID  string   `json:"revision_id"`
	BlockID     string   `json:"block_id"`
	RawStart    int      `json:"raw_start"`
	RawEnd      int      `json:"raw_end"`
	Exact       string   `json:"exact"`
	Prefix      string   `json:"prefix,omitempty"`
	Suffix      string   `json:"suffix,omitempty"`
	SectionPath []string `json:"section_path,omitempty"`
	PageLabel   string   `json:"page_label,omitempty"`
}

// PinboardItem represents one evidence passage pinned by the user for focused Q&A or outputs.
type PinboardItem struct {
	ID        string   `json:"id"`
	BookTitle string   `json:"book_title,omitempty"`
	Note      string   `json:"note,omitempty"`
	Ref       QueryRef `json:"ref"`
	AddedAt   string   `json:"added_at"`
}

// Pinboard stores user-pinned evidence passages in workspace/pinboard.json.
type Pinboard struct {
	Items     []PinboardItem `json:"items"`
	Version   int64          `json:"version"`
	UpdatedAt string         `json:"updated_at"`
}

// OutputDoc represents a generated deliverable (Markdown, PPT Deck, or Outline) with source citations.
type OutputDoc struct {
	ID        string        `json:"id"`
	Kind      string        `json:"kind"` // "md" | "ppt" | "outline"
	Title     string        `json:"title"`
	ThreadID  string        `json:"thread_id,omitempty"`
	Summary   string        `json:"summary"`
	Markdown  string        `json:"markdown,omitempty"`
	Slides    []OutputSlide `json:"slides,omitempty"`
	Rows      []OutlineRow  `json:"rows,omitempty"`
	Cites     []string      `json:"cites,omitempty"`
	QueryRefs []QueryRef    `json:"query_refs,omitempty"`
	Version   int64         `json:"version"`
	CreatedAt string        `json:"created_at,omitempty"`
	UpdatedAt string        `json:"updated_at"`
}

// AgentTraceStep records one tool-execution step performed by the research agent.
type AgentTraceStep struct {
	Tool    string `json:"tool"`
	Summary string `json:"summary,omitempty"`
	Error   string `json:"error,omitempty"`
}

// ThreadMessage represents one turn in a library Q&A conversation.
type ThreadMessage struct {
	ID            string           `json:"id"`
	Role          string           `json:"role"` // "user" | "assistant"
	Text          string           `json:"text"`
	Model         string           `json:"model,omitempty"`
	Cites         []string         `json:"cites,omitempty"`
	QueryRefs     []QueryRef       `json:"query_refs,omitempty"`
	Trace         []AgentTraceStep `json:"trace,omitempty"`
	PartialReason string           `json:"partial_reason,omitempty"`
	ScopeSummary  string           `json:"scope_summary,omitempty"`
	ScopeBookIDs  []string         `json:"scope_book_ids,omitempty"`
	OutputID      string           `json:"output_id,omitempty"`
	Failed        bool             `json:"failed,omitempty"`
	SpentUSD      float64          `json:"spent_usd,omitempty"`
	CreatedAt     string           `json:"created_at"`
}

// Thread represents a multi-turn Q&A session scoped to a library (and optional book subset).
type Thread struct {
	ID               string          `json:"id"`
	Title            string          `json:"title"`
	BookIDs          []string        `json:"book_ids,omitempty"`
	Model            string          `json:"model,omitempty"`
	Depth            string          `json:"depth,omitempty"` // "" | "fast" | "standard" | "deep"
	Scope            model.Scope     `json:"scope,omitempty"`
	ScopeShelfIDs    []string        `json:"scope_shelf_ids,omitempty"`
	SelectedEvidence []QueryRef      `json:"selected_evidence,omitempty"`
	Messages         []ThreadMessage `json:"messages"`
	Archived         bool            `json:"archived,omitempty"`
	Pinned           bool            `json:"pinned,omitempty"`
	Version          int64           `json:"version"`
	UpdatedAt        string          `json:"updated_at"`
}

// SortThreads orders threads with pinned threads first, then UpdatedAt descending.
// When timestamps match (or are empty), existing relative order is preserved unless
// both timestamps are empty, in which case ID ascending breaks ties deterministically.
func SortThreads(threads []Thread) {
	sort.SliceStable(threads, func(i, j int) bool {
		a, b := threads[i], threads[j]
		if a.Pinned != b.Pinned {
			return a.Pinned
		}
		if a.UpdatedAt != b.UpdatedAt {
			return a.UpdatedAt > b.UpdatedAt
		}
		if a.UpdatedAt == "" && b.UpdatedAt == "" {
			return a.ID < b.ID
		}
		return false
	})
}

// WorkspaceData aggregates threads, outputs, and annotations for a library.
type WorkspaceData struct {
	Threads     []Thread     `json:"threads"`
	Outputs     []OutputDoc  `json:"outputs"`
	Annotations []Annotation `json:"annotations"`
}

// ErrVersionConflict is returned when an object on disk is newer than the caller's copy.
var ErrVersionConflict = errors.New("workspace: version conflict")

// VersionConflictError reports which object lost an optimistic-concurrency check.
type VersionConflictError struct {
	Kind         string
	ID           string
	LocalVersion int64
	DiskVersion  int64
}

func (e *VersionConflictError) Error() string {
	return fmt.Sprintf("workspace: %s %s version conflict: local %d, disk %d", e.Kind, e.ID, e.LocalVersion, e.DiskVersion)
}

func (e *VersionConflictError) Unwrap() error { return ErrVersionConflict }

// NewID returns a cryptographically random object ID with the given prefix (e.g. ann_...).
func NewID(prefix string) string {
	if !validPrefix(prefix) {
		prefix = "id"
	}
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(fmt.Sprintf("workspace: crypto/rand failed: %v", err))
	}
	return prefix + "_" + hex.EncodeToString(b[:])
}

func validPrefix(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '_' && r != '-' {
			return false
		}
	}
	return true
}

func workspaceDir(libRoot string) string { return filepath.Join(libRoot, workspaceDirName) }
func annotationsDir(libRoot string) string {
	return filepath.Join(workspaceDir(libRoot), annotationsDirName)
}
func outputsDir(libRoot string) string { return filepath.Join(workspaceDir(libRoot), outputsDirName) }
func threadsDir(libRoot string) string { return filepath.Join(workspaceDir(libRoot), threadsDirName) }

func annotationsPath(libRoot, bookID string) string {
	return filepath.Join(annotationsDir(libRoot), bookID+".json")
}

func outputPath(libRoot, outputID string) string {
	return filepath.Join(outputsDir(libRoot), outputID+".json")
}

func threadPath(libRoot, threadID string) string {
	return filepath.Join(threadsDir(libRoot), threadID+".json")
}

func validateRoot(libRoot string) error {
	if strings.TrimSpace(libRoot) == "" {
		return fmt.Errorf("workspace: empty library root")
	}
	return nil
}

func validateName(kind, name string) error {
	if strings.TrimSpace(name) == "" {
		return fmt.Errorf("workspace: empty %s", kind)
	}
	if name == "." || name == ".." || strings.ContainsAny(name, "/\\:*?\"<>|\x00") {
		return fmt.Errorf("workspace: invalid %s %q", kind, name)
	}
	return nil
}

func writeJSONAtomic(path string, v any) error {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("workspace: encode %s: %w", path, err)
	}
	raw = append(raw, '\n')
	return writeBytesAtomic(path, raw)
}

func writeBytesAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("workspace: create dir %s: %w", dir, err)
	}
	f, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return fmt.Errorf("workspace: create temp file in %s: %w", dir, err)
	}
	tmp := f.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmp)
		}
	}()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return fmt.Errorf("workspace: write %s: %w", path, err)
	}
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return fmt.Errorf("workspace: chmod %s: %w", path, err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("workspace: sync %s: %w", path, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("workspace: close %s: %w", path, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("workspace: replace %s: %w", path, err)
	}
	cleanup = false
	return nil
}

func existingVersion(path string) (int64, bool, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, false, nil
		}
		return 0, false, fmt.Errorf("workspace: read %s: %w", path, err)
	}
	var head struct {
		Version int64 `json:"version"`
	}
	if err := json.Unmarshal(raw, &head); err != nil {
		return 0, true, fmt.Errorf("workspace: decode %s: %w", path, err)
	}
	return head.Version, true, nil
}

func fileExists(path string) (bool, error) {
	_, err := os.Stat(path)
	if err == nil {
		return true, nil
	}
	if os.IsNotExist(err) {
		return false, nil
	}
	return false, fmt.Errorf("workspace: stat %s: %w", path, err)
}

// LoadThread loads a thread by ID. A missing file yields a zero Thread and nil error.
func LoadThread(libRoot, id string) (Thread, error) {
	var th Thread
	if err := validateRoot(libRoot); err != nil {
		return th, err
	}
	if err := validateName("thread id", id); err != nil {
		return th, err
	}
	raw, err := os.ReadFile(threadPath(libRoot, id))
	if err != nil {
		if os.IsNotExist(err) {
			return th, nil
		}
		return th, fmt.Errorf("workspace: read thread %s: %w", id, err)
	}
	if err := json.Unmarshal(raw, &th); err != nil {
		return Thread{}, fmt.Errorf("workspace: decode thread %s: %w", id, err)
	}
	return th, nil
}

// SaveThread atomically persists a thread and increments its Version with optimistic concurrency.
func SaveThread(libRoot string, th *Thread) error {
	if th == nil {
		return fmt.Errorf("workspace: nil thread")
	}
	if err := validateRoot(libRoot); err != nil {
		return err
	}
	if err := validateName("thread id", th.ID); err != nil {
		return err
	}
	unlock, err := lockWorkspaceKind(libRoot, "threads")
	if err != nil {
		return err
	}
	defer unlock()
	p := threadPath(libRoot, th.ID)
	diskVer, exists, err := existingVersion(p)
	if err != nil {
		return err
	}
	if exists && diskVer > th.Version {
		return &VersionConflictError{Kind: "thread", ID: th.ID, LocalVersion: th.Version, DiskVersion: diskVer}
	}
	next := th.Version + 1
	if exists && diskVer >= next {
		next = diskVer + 1
	}
	out := *th
	out.Version = next
	if err := writeJSONAtomic(p, &out); err != nil {
		return err
	}
	th.Version = next
	return nil
}

// DeleteThread removes a thread file; deleting a missing thread is a no-op.
func DeleteThread(libRoot, id string) error {
	if err := validateRoot(libRoot); err != nil {
		return err
	}
	if err := validateName("thread id", id); err != nil {
		return err
	}
	unlock, err := lockWorkspaceKind(libRoot, "threads")
	if err != nil {
		return err
	}
	defer unlock()
	if err := os.Remove(threadPath(libRoot, id)); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("workspace: delete thread %s: %w", id, err)
	}
	return nil
}

// LoadOutput loads an output document by ID. A missing file yields a zero OutputDoc and nil error.
func LoadOutput(libRoot, id string) (OutputDoc, error) {
	var doc OutputDoc
	if err := validateRoot(libRoot); err != nil {
		return doc, err
	}
	if err := validateName("output id", id); err != nil {
		return doc, err
	}
	raw, err := os.ReadFile(outputPath(libRoot, id))
	if err != nil {
		if os.IsNotExist(err) {
			return doc, nil
		}
		return doc, fmt.Errorf("workspace: read output %s: %w", id, err)
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return OutputDoc{}, fmt.Errorf("workspace: decode output %s: %w", id, err)
	}
	return doc, nil
}

// SaveOutput atomically persists an output document and increments its Version with optimistic concurrency.
func SaveOutput(libRoot string, doc *OutputDoc) error {
	if doc == nil {
		return fmt.Errorf("workspace: nil output")
	}
	if err := validateRoot(libRoot); err != nil {
		return err
	}
	if err := validateName("output id", doc.ID); err != nil {
		return err
	}
	unlock, err := lockWorkspaceKind(libRoot, "outputs")
	if err != nil {
		return err
	}
	defer unlock()
	p := outputPath(libRoot, doc.ID)
	diskVer, exists, err := existingVersion(p)
	if err != nil {
		return err
	}
	if exists && diskVer > doc.Version {
		return &VersionConflictError{Kind: "output", ID: doc.ID, LocalVersion: doc.Version, DiskVersion: diskVer}
	}
	next := doc.Version + 1
	if exists && diskVer >= next {
		next = diskVer + 1
	}
	out := *doc
	out.Version = next
	if err := writeJSONAtomic(p, &out); err != nil {
		return err
	}
	doc.Version = next
	return nil
}

// DeleteOutput removes an output file; deleting a missing output is a no-op.
func DeleteOutput(libRoot, id string) error {
	if err := validateRoot(libRoot); err != nil {
		return err
	}
	if err := validateName("output id", id); err != nil {
		return err
	}
	unlock, err := lockWorkspaceKind(libRoot, "outputs")
	if err != nil {
		return err
	}
	defer unlock()
	if err := os.Remove(outputPath(libRoot, id)); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("workspace: delete output %s: %w", id, err)
	}
	return nil
}

func lockAnnotations(libRoot string) (func(), error) {
	return library.AcquireLockPath(context.Background(), filepath.Join(workspaceDir(libRoot), ".annotations.lock"))
}

func lockWorkspaceKind(libRoot, kind string) (func(), error) {
	return library.AcquireLockPath(context.Background(), filepath.Join(workspaceDir(libRoot), "."+kind+".lock"))
}

func loadBookAnnotations(libRoot, bookID string) ([]Annotation, error) {
	p := annotationsPath(libRoot, bookID)
	raw, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("workspace: read annotations %s: %w", p, err)
	}
	var anns []Annotation
	if err := json.Unmarshal(raw, &anns); err != nil {
		return nil, fmt.Errorf("workspace: decode annotations %s: %w", p, err)
	}
	return anns, nil
}

func saveBookAnnotations(libRoot, bookID string, anns []Annotation) error {
	if anns == nil {
		anns = []Annotation{}
	}
	return writeJSONAtomic(annotationsPath(libRoot, bookID), anns)
}

// LoadBookAnnotations loads all annotations for a book. A missing file yields nil and nil error.
func LoadBookAnnotations(libRoot, bookID string) ([]Annotation, error) {
	if err := validateRoot(libRoot); err != nil {
		return nil, err
	}
	if err := validateName("book id", bookID); err != nil {
		return nil, err
	}
	unlock, err := lockAnnotations(libRoot)
	if err != nil {
		return nil, err
	}
	defer unlock()
	return loadBookAnnotations(libRoot, bookID)
}

// SaveBookAnnotations atomically replaces the annotation slice stored for a book.
func SaveBookAnnotations(libRoot, bookID string, anns []Annotation) error {
	if err := validateRoot(libRoot); err != nil {
		return err
	}
	if err := validateName("book id", bookID); err != nil {
		return err
	}
	unlock, err := lockAnnotations(libRoot)
	if err != nil {
		return err
	}
	defer unlock()
	return saveBookAnnotations(libRoot, bookID, anns)
}

// UpdateBookAnnotations reads, transforms, and conditionally writes a book's
// annotations under the same lock as LoadBookAnnotations and SaveBookAnnotations.
func UpdateBookAnnotations(libRoot, bookID string, fn func([]Annotation) ([]Annotation, bool, error)) error {
	if fn == nil {
		return fmt.Errorf("workspace: nil annotation updater")
	}
	if err := validateRoot(libRoot); err != nil {
		return err
	}
	if err := validateName("book id", bookID); err != nil {
		return err
	}
	unlock, err := lockAnnotations(libRoot)
	if err != nil {
		return err
	}
	defer unlock()
	anns, err := loadBookAnnotations(libRoot, bookID)
	if err != nil {
		return err
	}
	next, changed, err := fn(anns)
	if err != nil || !changed {
		return err
	}
	return saveBookAnnotations(libRoot, bookID, next)
}

// LoadWorkspaceData loads all threads, outputs, and annotations for a library.
// Missing directories yield empty slices; malformed or unreadable files return an error.
func LoadWorkspaceData(libRoot string) (WorkspaceData, error) {
	var data WorkspaceData
	if err := validateRoot(libRoot); err != nil {
		return data, err
	}
	threads, err := loadJSONObjects[Thread](threadsDir(libRoot))
	if err != nil {
		return WorkspaceData{}, err
	}
	outputs, err := loadJSONObjects[OutputDoc](outputsDir(libRoot))
	if err != nil {
		return WorkspaceData{}, err
	}
	anns, err := loadAllAnnotations(libRoot)
	if err != nil {
		return WorkspaceData{}, err
	}
	SortThreads(threads)
	data.Threads = threads
	data.Outputs = outputs
	data.Annotations = anns
	return data, nil
}

func loadJSONObjects[T any](dir string) ([]T, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("workspace: read dir %s: %w", dir, err)
	}
	out := make([]T, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		p := filepath.Join(dir, e.Name())
		raw, err := os.ReadFile(p)
		if err != nil {
			return nil, fmt.Errorf("workspace: read %s: %w", p, err)
		}
		var obj T
		if err := json.Unmarshal(raw, &obj); err != nil {
			return nil, fmt.Errorf("workspace: decode %s: %w", p, err)
		}
		out = append(out, obj)
	}
	return out, nil
}

func loadAllAnnotations(libRoot string) ([]Annotation, error) {
	dir := annotationsDir(libRoot)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("workspace: read dir %s: %w", dir, err)
	}
	var out []Annotation
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		p := filepath.Join(dir, e.Name())
		raw, err := os.ReadFile(p)
		if err != nil {
			return nil, fmt.Errorf("workspace: read %s: %w", p, err)
		}
		var anns []Annotation
		if err := json.Unmarshal(raw, &anns); err != nil {
			return nil, fmt.Errorf("workspace: decode %s: %w", p, err)
		}
		out = append(out, anns...)
	}
	return out, nil
}

func pinboardPath(libRoot string) string {
	return filepath.Join(workspaceDir(libRoot), "pinboard.json")
}

// LoadPinboard loads workspace/pinboard.json. Missing file returns empty Pinboard.
func LoadPinboard(libRoot string) (Pinboard, error) {
	var pb Pinboard
	if err := validateRoot(libRoot); err != nil {
		return pb, err
	}
	raw, err := os.ReadFile(pinboardPath(libRoot))
	if err != nil {
		if os.IsNotExist(err) {
			return pb, nil
		}
		return pb, fmt.Errorf("workspace: read pinboard: %w", err)
	}
	if err := json.Unmarshal(raw, &pb); err != nil {
		return Pinboard{}, fmt.Errorf("workspace: decode pinboard: %w", err)
	}
	return pb, nil
}

// SavePinboard atomically persists workspace/pinboard.json with optimistic concurrency under a workspace lock.
func SavePinboard(libRoot string, pb *Pinboard) error {
	if pb == nil {
		return fmt.Errorf("workspace: nil pinboard")
	}
	if err := validateRoot(libRoot); err != nil {
		return err
	}
	unlock, err := library.AcquireLockPath(context.Background(), filepath.Join(libRoot, workspaceDirName, ".pinboard.lock"))
	if err != nil {
		return err
	}
	defer unlock()

	p := pinboardPath(libRoot)
	diskVer, exists, err := existingVersion(p)
	if err != nil {
		return err
	}
	if exists && diskVer > pb.Version {
		return &VersionConflictError{Kind: "pinboard", ID: "pinboard", LocalVersion: pb.Version, DiskVersion: diskVer}
	}
	next := pb.Version + 1
	if exists && diskVer >= next {
		next = diskVer + 1
	}
	out := *pb
	out.Version = next
	if err := writeJSONAtomic(p, &out); err != nil {
		return err
	}
	pb.Version = next
	return nil
}

// Bookmark represents an explicit user reading bookmark stored in workspace/bookmarks.json.
type Bookmark struct {
	ID           string `json:"id"`
	BookID       string `json:"book_id"`
	BookTitle    string `json:"book_title,omitempty"`
	SectionID    string `json:"section_id"`
	SectionTitle string `json:"section_title,omitempty"`
	PassageIdx   int    `json:"passage_idx,omitempty"`
	Label        string `json:"label,omitempty"`
	CreatedAt    string `json:"created_at"`
}

// Bookmarks persists user-saved reader bookmarks outside rebuildable caches.
type Bookmarks struct {
	Items     []Bookmark `json:"items"`
	Version   int64      `json:"version"`
	UpdatedAt string     `json:"updated_at"`
}

func bookmarksPath(libRoot string) string {
	return filepath.Join(workspaceDir(libRoot), "bookmarks.json")
}

// LoadBookmarks loads workspace/bookmarks.json. Missing file returns empty Bookmarks.
func LoadBookmarks(libRoot string) (Bookmarks, error) {
	var bm Bookmarks
	if err := validateRoot(libRoot); err != nil {
		return bm, err
	}
	raw, err := os.ReadFile(bookmarksPath(libRoot))
	if err != nil {
		if os.IsNotExist(err) {
			return bm, nil
		}
		return bm, fmt.Errorf("workspace: read bookmarks: %w", err)
	}
	if err := json.Unmarshal(raw, &bm); err != nil {
		return Bookmarks{}, fmt.Errorf("workspace: decode bookmarks: %w", err)
	}
	return bm, nil
}

// SaveBookmarks atomically persists workspace/bookmarks.json with optimistic concurrency under a workspace lock.
func SaveBookmarks(libRoot string, bm *Bookmarks) error {
	if bm == nil {
		return fmt.Errorf("workspace: nil bookmarks")
	}
	if err := validateRoot(libRoot); err != nil {
		return err
	}
	unlock, err := library.AcquireLockPath(context.Background(), filepath.Join(libRoot, workspaceDirName, ".bookmarks.lock"))
	if err != nil {
		return err
	}
	defer unlock()

	p := bookmarksPath(libRoot)
	diskVer, exists, err := existingVersion(p)
	if err != nil {
		return err
	}
	if exists && diskVer > bm.Version {
		return &VersionConflictError{Kind: "bookmarks", ID: "bookmarks", LocalVersion: bm.Version, DiskVersion: diskVer}
	}
	next := bm.Version + 1
	if exists && diskVer >= next {
		next = diskVer + 1
	}
	out := *bm
	out.Version = next
	if err := writeJSONAtomic(p, &out); err != nil {
		return err
	}
	bm.Version = next
	return nil
}
