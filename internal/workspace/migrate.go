package workspace

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// MigrationResult reports what MigrateLegacyWorkspace did.
type MigrationResult struct {
	Migrated        bool     `json:"migrated"`
	AlreadyMigrated bool     `json:"already_migrated,omitempty"`
	Conflict        bool     `json:"conflict,omitempty"`
	FromArdea       bool     `json:"from_ardea,omitempty"`
	Sources         []string `json:"sources,omitempty"`
	Backups         []string `json:"backups,omitempty"`
	Threads         int      `json:"threads"`
	Outputs         int      `json:"outputs"`
	Annotations     int      `json:"annotations"`
	RenamedIDs      int      `json:"renamed_ids,omitempty"`
	MigratedAt      string   `json:"migrated_at,omitempty"`
}

type migrationMarker struct {
	Version     int               `json:"version"`
	MigratedAt  string            `json:"migrated_at"`
	Sources     []string          `json:"sources,omitempty"`
	Consumed    map[string]string `json:"consumed,omitempty"`
	Backups     []string          `json:"backups,omitempty"`
	Threads     int               `json:"threads"`
	Outputs     int               `json:"outputs"`
	Annotations int               `json:"annotations"`
	RenamedIDs  int               `json:"renamed_ids,omitempty"`
	FromArdea   bool              `json:"from_ardea"`
	Conflict    bool              `json:"conflict,omitempty"`
}

type legacySource struct {
	relPath    string
	backupName string
	fromArdea  bool
}

// Legacy workspace.json files lived inside .ardea* cache directories, which Reindex wipes.
var legacySources = []legacySource{
	{relPath: filepath.Join(".ardea", "workspace.json"), backupName: "ardea-workspace.json", fromArdea: true},
	{relPath: filepath.Join(".ardea.old", "workspace.json"), backupName: "ardea-old-workspace.json", fromArdea: true},
}

type pendingLegacy struct {
	src  legacySource
	abs  string
	raw  []byte
	hash string
}

type migrationCounter struct {
	threads     int
	outputs     int
	annotations int
	renamed     int
}

// MigrateLegacyWorkspace idempotently migrates legacy .ardea/workspace.json and
// .ardea.old/workspace.json files into per-object workspace/ storage, backing up
// the originals first. Conflicting objects with the same ID are both preserved by
// renaming the incoming copy. The legacy files themselves are left untouched.
func MigrateLegacyWorkspace(libRoot string) (*MigrationResult, error) {
	if err := validateRoot(libRoot); err != nil {
		return nil, err
	}

	marker, hasMarker, err := loadMigrationMarker(libRoot)
	if err != nil {
		return nil, err
	}

	var pending []pendingLegacy
	for _, src := range legacySources {
		abs := filepath.Join(libRoot, src.relPath)
		raw, err := os.ReadFile(abs)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, fmt.Errorf("workspace: read legacy %s: %w", abs, err)
		}
		sum := sha256.Sum256(raw)
		hash := hex.EncodeToString(sum[:])
		key := filepath.ToSlash(src.relPath)
		if hasMarker && marker.Consumed[key] == hash {
			continue
		}
		pending = append(pending, pendingLegacy{src: src, abs: abs, raw: raw, hash: hash})
	}

	if len(pending) == 0 {
		if hasMarker {
			return &MigrationResult{
				AlreadyMigrated: true,
				Conflict:        marker.Conflict,
				FromArdea:       marker.FromArdea,
				Sources:         append([]string(nil), marker.Sources...),
				Backups:         append([]string(nil), marker.Backups...),
				Threads:         marker.Threads,
				Outputs:         marker.Outputs,
				Annotations:     marker.Annotations,
				RenamedIDs:      marker.RenamedIDs,
				MigratedAt:      marker.MigratedAt,
			}, nil
		}
		return &MigrationResult{}, nil
	}

	conflict := false
	for i := 1; i < len(pending); i++ {
		if !bytes.Equal(pending[0].raw, pending[i].raw) {
			conflict = true
			break
		}
	}

	// Parse every unique legacy payload before touching workspace/ so a corrupt
	// file fails the whole migration without leaving partial state behind.
	type parsedLegacy struct {
		data WorkspaceData
	}
	var parsed []parsedLegacy
	seenHash := make(map[string]bool, len(pending))
	for _, p := range pending {
		if seenHash[p.hash] {
			continue
		}
		seenHash[p.hash] = true
		var data WorkspaceData
		if err := json.Unmarshal(p.raw, &data); err != nil {
			return nil, fmt.Errorf("workspace: decode legacy workspace %s: %w", p.abs, err)
		}
		parsed = append(parsed, parsedLegacy{data: data})
	}

	backupDir := filepath.Join(workspaceDir(libRoot), migrationBackupDirName)
	var newBackups []string
	for _, p := range pending {
		absBackup, err := backupLegacy(backupDir, p.src.backupName, p.raw)
		if err != nil {
			return nil, err
		}
		newBackups = append(newBackups, relToRoot(libRoot, absBackup))
	}

	seenThreads := make(map[string]Thread)
	seenOutputs := make(map[string]OutputDoc)
	var cnt migrationCounter
	for _, item := range parsed {
		if err := applyParsedLegacy(libRoot, item.data, seenThreads, seenOutputs, &cnt); err != nil {
			return nil, err
		}
	}

	migratedAt := time.Now().UTC().Format(time.RFC3339)
	next := migrationMarker{
		Version:     migrationMarkerVersion,
		MigratedAt:  migratedAt,
		Consumed:    map[string]string{},
		Threads:     cnt.threads,
		Outputs:     cnt.outputs,
		Annotations: cnt.annotations,
		RenamedIDs:  cnt.renamed,
		Conflict:    conflict,
	}
	for _, p := range pending {
		if p.src.fromArdea {
			next.FromArdea = true
		}
		next.Consumed[filepath.ToSlash(p.src.relPath)] = p.hash
		next.Sources = appendUnique(next.Sources, filepath.ToSlash(p.src.relPath))
	}
	for _, b := range newBackups {
		next.Backups = appendUnique(next.Backups, b)
	}
	if hasMarker {
		for k, v := range marker.Consumed {
			if _, ok := next.Consumed[k]; !ok {
				next.Consumed[k] = v
			}
		}
		for _, s := range marker.Sources {
			next.Sources = appendUnique(next.Sources, s)
		}
		for _, b := range marker.Backups {
			next.Backups = appendUnique(next.Backups, b)
		}
		next.Threads += marker.Threads
		next.Outputs += marker.Outputs
		next.Annotations += marker.Annotations
		next.RenamedIDs += marker.RenamedIDs
		next.FromArdea = next.FromArdea || marker.FromArdea
		next.Conflict = next.Conflict || marker.Conflict
	}

	markerPath := filepath.Join(workspaceDir(libRoot), migrationMarkerName)
	if err := writeJSONAtomic(markerPath, &next); err != nil {
		return nil, err
	}

	return &MigrationResult{
		Migrated:    true,
		Conflict:    next.Conflict,
		FromArdea:   next.FromArdea,
		Sources:     append([]string(nil), next.Sources...),
		Backups:     append([]string(nil), next.Backups...),
		Threads:     next.Threads,
		Outputs:     next.Outputs,
		Annotations: next.Annotations,
		RenamedIDs:  next.RenamedIDs,
		MigratedAt:  next.MigratedAt,
	}, nil
}

func loadMigrationMarker(libRoot string) (*migrationMarker, bool, error) {
	p := filepath.Join(workspaceDir(libRoot), migrationMarkerName)
	raw, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("workspace: read migration marker %s: %w", p, err)
	}
	var m migrationMarker
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, false, fmt.Errorf("workspace: decode migration marker %s: %w", p, err)
	}
	return &m, true, nil
}

func backupLegacy(backupDir, baseName string, raw []byte) (string, error) {
	if err := os.MkdirAll(backupDir, 0o755); err != nil {
		return "", fmt.Errorf("workspace: create migration backup dir %s: %w", backupDir, err)
	}
	name := baseName
	for i := 2; ; i++ {
		p := filepath.Join(backupDir, name)
		existing, err := os.ReadFile(p)
		if err == nil {
			if bytes.Equal(existing, raw) {
				return p, nil
			}
			ext := filepath.Ext(baseName)
			name = fmt.Sprintf("%s-%d%s", strings.TrimSuffix(baseName, ext), i, ext)
			continue
		}
		if !os.IsNotExist(err) {
			return "", fmt.Errorf("workspace: read migration backup %s: %w", p, err)
		}
		if err := writeBytesAtomic(p, raw); err != nil {
			return "", err
		}
		return p, nil
	}
}

func relToRoot(libRoot, abs string) string {
	rel, err := filepath.Rel(libRoot, abs)
	if err != nil {
		return filepath.ToSlash(abs)
	}
	return filepath.ToSlash(rel)
}

func appendUnique(list []string, v string) []string {
	for _, existing := range list {
		if existing == v {
			return list
		}
	}
	return append(list, v)
}

func applyParsedLegacy(libRoot string, data WorkspaceData, seenThreads map[string]Thread, seenOutputs map[string]OutputDoc, cnt *migrationCounter) error {
	threads, threadRenames, err := applyLegacyThreads(libRoot, data.Threads, seenThreads, cnt)
	if err != nil {
		return err
	}
	outputs, outputRenames, err := applyLegacyOutputs(libRoot, data.Outputs, seenOutputs, cnt)
	if err != nil {
		return err
	}
	for i := range threads {
		for j := range threads[i].Messages {
			if newID, ok := outputRenames[threads[i].Messages[j].OutputID]; ok {
				threads[i].Messages[j].OutputID = newID
			}
		}
	}
	for i := range outputs {
		if newID, ok := threadRenames[outputs[i].ThreadID]; ok {
			outputs[i].ThreadID = newID
		}
	}
	for i := range threads {
		seenThreads[threads[i].ID] = threads[i]
		if err := writeJSONAtomic(threadPath(libRoot, threads[i].ID), &threads[i]); err != nil {
			return err
		}
	}
	for i := range outputs {
		seenOutputs[outputs[i].ID] = outputs[i]
		if err := writeJSONAtomic(outputPath(libRoot, outputs[i].ID), &outputs[i]); err != nil {
			return err
		}
	}
	return applyLegacyAnnotations(libRoot, data.Annotations, cnt)
}

func applyLegacyThreads(libRoot string, in []Thread, seen map[string]Thread, cnt *migrationCounter) ([]Thread, map[string]string, error) {
	var out []Thread
	renames := map[string]string{}
	for _, t := range in {
		normalizeLegacyThread(&t)
		cnt.threads++
		if err := validateName("thread id", t.ID); err != nil {
			oldID := t.ID
			newID := NewID("thr")
			renames[oldID] = newID
			t.ID = newID
			t.Version = 1
			cnt.renamed++
			seen[t.ID] = t
			out = append(out, t)
			continue
		}
		existing, found, err := lookupSeenThread(libRoot, t.ID, seen)
		if err != nil {
			return nil, nil, err
		}
		if found {
			if sameThreadContent(existing, t) {
				seen[t.ID] = existing
				continue
			}
			newID, err := allocateUniqueThreadID(libRoot, seen)
			if err != nil {
				return nil, nil, err
			}
			renames[t.ID] = newID
			t.ID = newID
			t.Version = 1
			cnt.renamed++
		} else if t.Version <= 0 {
			t.Version = 1
		}
		seen[t.ID] = t
		out = append(out, t)
	}
	return out, renames, nil
}

func lookupSeenThread(libRoot, id string, seen map[string]Thread) (Thread, bool, error) {
	if existing, ok := seen[id]; ok {
		return existing, true, nil
	}
	found, err := fileExists(threadPath(libRoot, id))
	if err != nil || !found {
		return Thread{}, false, err
	}
	existing, err := LoadThread(libRoot, id)
	if err != nil {
		return Thread{}, false, err
	}
	seen[id] = existing
	return existing, true, nil
}

func allocateUniqueThreadID(libRoot string, seen map[string]Thread) (string, error) {
	for range 10 {
		id := NewID("thr")
		if _, ok := seen[id]; ok {
			continue
		}
		found, err := fileExists(threadPath(libRoot, id))
		if err != nil {
			return "", err
		}
		if !found {
			return id, nil
		}
	}
	return "", fmt.Errorf("workspace: could not allocate unique thread id")
}

func applyLegacyOutputs(libRoot string, in []OutputDoc, seen map[string]OutputDoc, cnt *migrationCounter) ([]OutputDoc, map[string]string, error) {
	var out []OutputDoc
	renames := map[string]string{}
	for _, doc := range in {
		normalizeLegacyOutput(&doc)
		cnt.outputs++
		if err := validateName("output id", doc.ID); err != nil {
			oldID := doc.ID
			newID := NewID("out")
			renames[oldID] = newID
			doc.ID = newID
			doc.Version = 1
			cnt.renamed++
			seen[doc.ID] = doc
			out = append(out, doc)
			continue
		}
		existing, found, err := lookupSeenOutput(libRoot, doc.ID, seen)
		if err != nil {
			return nil, nil, err
		}
		if found {
			if sameOutputContent(existing, doc) {
				seen[doc.ID] = existing
				continue
			}
			newID, err := allocateUniqueOutputID(libRoot, seen)
			if err != nil {
				return nil, nil, err
			}
			renames[doc.ID] = newID
			doc.ID = newID
			doc.Version = 1
			cnt.renamed++
		} else if doc.Version <= 0 {
			doc.Version = 1
		}
		seen[doc.ID] = doc
		out = append(out, doc)
	}
	return out, renames, nil
}

func lookupSeenOutput(libRoot, id string, seen map[string]OutputDoc) (OutputDoc, bool, error) {
	if existing, ok := seen[id]; ok {
		return existing, true, nil
	}
	found, err := fileExists(outputPath(libRoot, id))
	if err != nil || !found {
		return OutputDoc{}, false, err
	}
	existing, err := LoadOutput(libRoot, id)
	if err != nil {
		return OutputDoc{}, false, err
	}
	seen[id] = existing
	return existing, true, nil
}

func allocateUniqueOutputID(libRoot string, seen map[string]OutputDoc) (string, error) {
	for range 10 {
		id := NewID("out")
		if _, ok := seen[id]; ok {
			continue
		}
		found, err := fileExists(outputPath(libRoot, id))
		if err != nil {
			return "", err
		}
		if !found {
			return id, nil
		}
	}
	return "", fmt.Errorf("workspace: could not allocate unique output id")
}

func applyLegacyAnnotations(libRoot string, in []Annotation, cnt *migrationCounter) error {
	byBook := map[string][]Annotation{}
	var books []string
	for i, raw := range in {
		a := raw
		if strings.TrimSpace(a.BookID) == "" {
			return fmt.Errorf("workspace: legacy annotation #%d has empty book_id", i)
		}
		if err := validateName("book id", a.BookID); err != nil {
			return fmt.Errorf("workspace: legacy annotation #%d: %w", i, err)
		}
		normalizeLegacyAnnotation(&a)
		if _, ok := byBook[a.BookID]; !ok {
			books = append(books, a.BookID)
		}
		byBook[a.BookID] = append(byBook[a.BookID], a)
		cnt.annotations++
	}
	for _, bookID := range books {
		existing, err := LoadBookAnnotations(libRoot, bookID)
		if err != nil {
			return err
		}
		byID := make(map[string]int, len(existing))
		for i := range existing {
			if existing[i].ID != "" {
				byID[existing[i].ID] = i
			}
		}
		changed := false
		for _, a := range byBook[bookID] {
			if idx, ok := byID[a.ID]; ok {
				if sameAnnotationContent(existing[idx], a) {
					continue
				}
				newID, err := allocateUniqueAnnotationID(byID)
				if err != nil {
					return err
				}
				a.ID = newID
				cnt.renamed++
			}
			existing = append(existing, a)
			byID[a.ID] = len(existing) - 1
			changed = true
		}
		if changed {
			if err := SaveBookAnnotations(libRoot, bookID, existing); err != nil {
				return err
			}
		}
	}
	return nil
}

func allocateUniqueAnnotationID(byID map[string]int) (string, error) {
	for range 10 {
		id := NewID("ann")
		if _, ok := byID[id]; !ok {
			return id, nil
		}
	}
	return "", fmt.Errorf("workspace: could not allocate unique annotation id")
}

func normalizeLegacyThread(t *Thread) {
	if t.ID == "" {
		t.ID = NewID("thr")
	}
	for i := range t.Messages {
		if t.Messages[i].ID == "" {
			t.Messages[i].ID = NewID("msg")
		}
	}
}

func normalizeLegacyOutput(doc *OutputDoc) {
	if doc.ID == "" {
		doc.ID = NewID("out")
	}
}

func normalizeLegacyAnnotation(a *Annotation) {
	if a.ID == "" {
		a.ID = NewID("ann")
	}
	if a.Scope == "" {
		switch {
		case a.Anchor != nil:
			a.Scope = AnnotationScopeAnchor
		case a.SectionID != "":
			a.Scope = AnnotationScopeSection
		default:
			a.Scope = AnnotationScopeBook
		}
	}
	if a.Original == nil && a.Quote != "" {
		a.Original = &AnnotationOriginal{Quote: a.Quote}
	}
}

func sameThreadContent(a, b Thread) bool {
	a.Version, b.Version = 0, 0
	a.Messages = append([]ThreadMessage(nil), a.Messages...)
	b.Messages = append([]ThreadMessage(nil), b.Messages...)
	for i := range a.Messages {
		a.Messages[i].ID = ""
	}
	for i := range b.Messages {
		b.Messages[i].ID = ""
	}
	ra, errA := json.Marshal(a)
	rb, errB := json.Marshal(b)
	return errA == nil && errB == nil && bytes.Equal(ra, rb)
}

func sameOutputContent(a, b OutputDoc) bool {
	a.Version, b.Version = 0, 0
	ra, errA := json.Marshal(a)
	rb, errB := json.Marshal(b)
	return errA == nil && errB == nil && bytes.Equal(ra, rb)
}

func sameAnnotationContent(a, b Annotation) bool {
	ra, errA := json.Marshal(a)
	rb, errB := json.Marshal(b)
	return errA == nil && errB == nil && bytes.Equal(ra, rb)
}
