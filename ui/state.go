package ui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/Lan-zk/ardea/internal/configimport"
	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/llm"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/pipeline"
	"github.com/Lan-zk/ardea/internal/service"
	"github.com/Lan-zk/ardea/ui/views"
	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	v "github.com/vivaui/viva/ui"
)

type App struct {
	svc                    *service.Service
	engine                 *pipeline.Engine
	ctx                    context.Context
	cancel                 context.CancelFunc
	workers                sync.WaitGroup
	wake                   app.Invalidator
	mu                     sync.Mutex
	pending                string
	finished               bool
	active, status, counts string
	busy                   bool
	books                  []model.Book
	pages                  []model.WikiPage
	graph                  views.Graph
	wiki                   views.Wiki
	reader                 views.Reader
	settings               views.Settings
	palette                views.Palette
	tree                   gfx.Tree
}

func NewApp(s *service.Service, e *pipeline.Engine) *App {
	a := &App{svc: s, engine: e, active: "map", status: "Ready"}
	a.ctx, a.cancel = context.WithCancel(context.Background())
	scope := a.tree.Feature("palette")
	a.palette.Dialog = v.DialogSpec{Title: "Search library", Width: 620, Scope: a.tree.ID(scope, "dialog"), DismissID: a.tree.ID(scope, "dismiss"), CloseID: a.tree.ID(scope, "close")}
	a.settings.Load(s.Lib.Config)
	a.settings.DetectMagpie()
	a.reload()
	return a
}

func (a *App) Close() {
	a.cancel()
	a.workers.Wait()
	if a.svc != nil {
		_ = a.svc.Close()
	}
}

func (a *App) importBooks(paths []string) {
	if len(paths) == 0 {
		return
	}
	if a.busy || a.wiki.Editing {
		a.status = "Finish the current job or edit first"
		return
	}
	a.busy = true
	a.status = fmt.Sprintf("Importing %d book(s)…", len(paths))
	a.workers.Add(1)
	go func() {
		defer a.workers.Done()
		added, skipped := 0, 0
		for i, p := range paths {
			a.publish(fmt.Sprintf("Import · %d/%d · %s", i+1, len(paths), filepath.Base(p)), false)
			res, err := a.svc.AddBook(a.ctx, p, service.AddOptions{})
			if err != nil {
				a.publish("Import failed: "+err.Error(), true)
				return
			}
			if res.Skipped {
				skipped++
			} else {
				added++
			}
		}
		a.publish(fmt.Sprintf("Imported · %d added, %d skipped", added, skipped), true)
	}()
}

func (a *App) switchLibrary(dir string) {
	if dir == "" {
		return
	}
	if a.busy || a.wiki.Editing {
		a.status = "Finish the current job or edit first"
		return
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		a.status = err.Error()
		return
	}
	if _, statErr := os.Stat(filepath.Join(abs, "ardea.toml")); os.IsNotExist(statErr) {
		if _, initErr := library.Init(abs); initErr != nil {
			a.status = initErr.Error()
			return
		}
		if snap, err := configimport.DiscoverMagpie(""); err == nil {
			if src, err := snap.FindSource(""); err == nil {
				if lib, err := library.Open(abs); err == nil {
					configimport.ApplyMagpieSource(&lib.Config, src, "", "")
					_ = configimport.SaveConfigAtomic(lib.Root, lib.Config)
				}
			}
		}
	}

	nextSvc, err := service.Open(abs)
	if err != nil {
		a.status = err.Error()
		return
	}
	if a.svc != nil {
		_ = a.svc.Close()
	}
	a.svc = nextSvc
	a.engine = pipeline.NewEngine(nextSvc.Lib, nextSvc.Meta, nextSvc.Lexical, nextSvc.Vector, nextSvc.Provider, nextSvc.Budget)
	a.wiki = views.Wiki{}
	a.reader = views.Reader{}
	a.settings.Load(nextSvc.Lib.Config)
	a.settings.DetectMagpie()
	_ = library.SaveDesktopState("", abs)
	a.reload()
	a.status = "Opened " + filepath.Base(abs)
}

func (a *App) reload() {
	books, err := a.svc.Meta.ListBooks(a.ctx)
	if err != nil {
		a.status = err.Error()
		return
	}
	pages, err := pipeline.ListWikiPages(a.svc.Lib)
	if err != nil {
		a.status = err.Error()
		return
	}
	tree, err := a.engine.LoadMap(a.ctx)
	if err != nil && !os.IsNotExist(err) {
		a.status = err.Error()
	}
	a.books, a.pages = books, pages
	a.graph.Load(tree, pages)
	a.palette.Refresh()
	a.updateCounts()
	if len(pages) > 0 {
		p := &pages[0]
		for i := range pages {
			if a.wiki.Page != nil && pages[i].Slug == a.wiki.Page.Slug {
				p = &pages[i]
			}
		}
		a.wiki.Select(p)
	} else {
		a.wiki = views.Wiki{}
	}
	if a.reader.Window != nil {
		ref := a.reader.Window.Target.BlockID
		if anchor := a.reader.Window.Anchor; anchor != nil {
			ref = anchor.AnchorID
		}
		a.jump(ref, false)
	}
}

func (a *App) open(slug string) {
	for i := range a.pages {
		if a.pages[i].Slug == slug {
			if a.wiki.Editing && a.wiki.Page.Slug != slug {
				a.status = "Save or cancel the current edit first"
				a.active = "wiki"
				return
			}
			if !a.wiki.Editing {
				a.wiki.Select(&a.pages[i])
			}
			a.active = "wiki"
			return
		}
	}
	a.status = "Page unavailable: " + slug
}

func (a *App) jump(ref string, activate bool) {
	if err := a.reader.Read(a.ctx, a.svc, ref); err != nil {
		a.status = err.Error()
		return
	}
	if activate {
		a.active = "reader"
	}
}

// Only the window thread changes view state. A job publishes one terminal result.
func (a *App) start(kind string) {
	if a.busy || a.wiki.Editing {
		a.status = "Finish the current job or edit first"
		return
	}
	a.busy = true
	a.status = kind + "…"
	slug := ""
	if a.wiki.Page != nil {
		slug = a.wiki.Page.Slug
	}
	a.workers.Add(1)
	go func() {
		defer a.workers.Done()
		msg, err := a.run(kind, slug)
		if err != nil {
			msg = err.Error()
		}
		a.publish(msg, true)
	}()
}

func (a *App) run(kind, slug string) (string, error) {
	switch kind {
	case "Test Connection":
		m := a.svc.Lib.Config.LLM.FastModel
		dur, reply, err := llm.ProbeConnection(a.ctx, a.svc.Provider, m)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Connected · %s · %dms (%s)", m, dur.Milliseconds(), reply), nil
	case "Run Lint":
		r, err := a.engine.Lint(a.ctx, pipeline.LintOptions{})
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Lint · %d errors, %d warnings", r.ErrorCount, r.WarningCount), nil
	case "Rebuild Page":
		return "Rebuilt " + slug, a.engine.RebuildPage(a.ctx, slug)
	case "Run Build (Preview)":
		r, err := a.engine.RunBuild(a.ctx, pipeline.BuildOptions{Mode: "preview", ProgressFn: func(stage string, done, total int, msg string) {
			a.publish(fmt.Sprintf("%s · %d/%d · %s", stage, done, total, msg), false)
		}, BudgetUSD: a.svc.Lib.Config.Build.DefaultBudget})
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Preview · %d pages written · $%.3f spent", r.PagesWritten, r.SpentUSD), nil
	default:
		return "", fmt.Errorf("unknown job %q", kind)
	}
}

// Coalesce progress between frames without blocking a worker on window shutdown.
func (a *App) publish(msg string, finished bool) {
	a.mu.Lock()
	a.pending, a.finished = msg, finished
	a.mu.Unlock()
	a.wake.Invalidate()
}

func (a *App) onWake() {
	a.mu.Lock()
	msg, finished := a.pending, a.finished
	a.pending, a.finished = "", false
	a.mu.Unlock()
	if msg != "" {
		a.status = msg
	}
	if finished {
		a.busy = false
		a.reload()
	}
}

func (a *App) updateCounts() {
	a.counts = fmt.Sprintf("%d books   /   %d pages   /   $%.2f budget", len(a.books), len(a.pages), a.svc.Lib.Config.Build.DefaultBudget)
}
