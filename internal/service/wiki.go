package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/wiki"
	"gopkg.in/yaml.v3"
)

func (s *Service) SaveWikiPage(ctx context.Context, slug, newBody string) (*model.WikiPage, error) {
	unlock, err := library.AcquireLock(ctx, s.Lib.Root)
	if err != nil {
		return nil, err
	}
	defer unlock()
	existing, err := wiki.ReadWikiPage(s.Lib, slug)
	if err != nil {
		return nil, err
	}
	rendered, err := wiki.RenderHumanEditedPage(existing, existing.Frontmatter, newBody)
	if err != nil {
		return nil, err
	}
	return s.writeWikiPage(ctx, existing.RelPath, rendered)
}

func (s *Service) ToggleWikiLock(ctx context.Context, slug string, locked bool) (*model.WikiPage, error) {
	unlock, err := library.AcquireLock(ctx, s.Lib.Root)
	if err != nil {
		return nil, err
	}
	defer unlock()
	existing, err := wiki.ReadWikiPage(s.Lib, slug)
	if err != nil {
		return nil, err
	}
	existing.Frontmatter.Locked = locked
	existing.Frontmatter.UpdatedAt = time.Now().UTC()
	rendered, err := wiki.MarshalPage(existing.Frontmatter, existing.Body)
	if err != nil {
		return nil, err
	}
	return s.writeWikiPage(ctx, existing.RelPath, rendered)
}

var noteMessageID = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

func (s *Service) SaveThreadNoteToWiki(ctx context.Context, threadID, msgID, title, markdown string) (*model.WikiPage, error) {
	if !noteMessageID.MatchString(msgID) {
		return nil, errors.New("invalid message ID")
	}
	unlock, err := library.AcquireLock(ctx, s.Lib.Root)
	if err != nil {
		return nil, err
	}
	defer unlock()
	rel := "notes/thread-" + msgID + ".md"
	if existing, done, err := s.checkExistingThreadNoteLocked(rel, markdown); err != nil {
		return nil, err
	} else if done {
		return existing, nil
	}
	fm := model.WikiFrontmatter{Title: title, Slug: "thread-" + msgID, PageType: "note", Locked: true, UpdatedAt: time.Now().UTC()}
	rendered, err := wiki.RenderHumanEditedPage(nil, fm, markdown)
	if err != nil {
		return nil, err
	}
	return s.writeWikiPage(ctx, rel, rendered)
}

func (s *Service) checkExistingThreadNoteLocked(rel, incomingBody string) (*model.WikiPage, bool, error) {
	data, err := os.ReadFile(filepath.Join(s.Lib.WikiDir(), filepath.FromSlash(rel)))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	existing, pErr := wiki.ParsePage(rel, string(data))
	if pErr != nil {
		return nil, false, fmt.Errorf("existing note %s cannot be parsed cleanly: %w", rel, pErr)
	}
	if strings.TrimSpace(existing.Body) == strings.TrimSpace(incomingBody) {
		return existing, true, nil
	}
	return nil, false, fmt.Errorf("wiki note %q already exists with different content; refusing to overwrite human edits", existing.Slug)
}

// The caller holds the library lock through both file replacement and backlink sync.
func (s *Service) writeWikiPage(ctx context.Context, rel, rendered string) (*model.WikiPage, error) {
	if err := writeBytesAtomic(filepath.Join(s.Lib.WikiDir(), filepath.FromSlash(rel)), []byte(rendered)); err != nil {
		return nil, err
	}
	page, err := wiki.ParsePage(rel, rendered)
	if err != nil {
		return nil, err
	}
	if err := wiki.SyncWikiPage(ctx, s.Meta, page); err != nil {
		return nil, err
	}
	return page, nil
}

func (s *Service) AddCurationMerge(ctx context.Context, canonical, alias string) error {
	canonical, alias = strings.TrimSpace(canonical), strings.TrimSpace(alias)
	if canonical == "" || alias == "" || canonical == alias {
		return errors.New("merge requires two distinct non-empty names")
	}
	unlock, err := library.AcquireLock(ctx, s.Lib.Root)
	if err != nil {
		return err
	}
	defer unlock()
	path := filepath.Join(s.Lib.Root, "curation", "merges.yaml")
	var merges model.CurationMerges
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := yaml.Unmarshal(data, &merges); err != nil {
		return err
	}
	pair := []string{canonical, alias}
	for _, existing := range merges.ForceMerge {
		if slices.Equal(existing, pair) {
			s.Lib.Merges = merges
			return nil
		}
	}
	merges.ForceMerge = append(merges.ForceMerge, pair)
	data, err = yaml.Marshal(merges)
	if err != nil {
		return err
	}
	if err := writeBytesAtomic(path, data); err != nil {
		return err
	}
	s.Lib.Merges = merges
	return nil
}
