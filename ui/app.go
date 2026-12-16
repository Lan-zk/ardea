package ui

import (
	"errors"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	v "github.com/vivaui/viva/ui"
)

func (a *App) Config() app.Config {
	theme := gfx.LightTheme()
	page := v.NewPage(v.PageConfig{Theme: &theme, View: a.draw})
	cfg := page.Config(app.Config{Tree: &a.tree, Title: "Ardea — Personal Library Knowledge Engine", Width: 1240, Height: 820, OnWake: a.onWake, Invalidator: &a.wake})
	return cfg
}

func (a *App) draw(c v.C) {
	v.Column(c).Fill().Pad(18).Gap(14).Children(func() {
		v.Row(c).FillWidth().Gap(8).Items(v.Center).Children(func() {
			v.Text(c, "Ardea").FontSize(22).Bold().Color(gfx.RGB24(0x126556)).Width(108)
			for _, tab := range [...]struct{ id, label string }{{"map", "Knowledge Map"}, {"wiki", "Wiki"}, {"reader", "Split Reader"}, {"settings", "Settings"}} {
				b := v.Button(c.Key(tab.id), tab.label)
				if a.active != tab.id {
					b.Ghost()
				}
				if b.Clicked() {
					a.active = tab.id
				}
			}
			v.Row(c).Grow(1)
			if v.Button(c, "Import Books").Outline().Disabled(a.busy || a.wiki.Editing).Clicked() {
				paths, err := app.OpenFiles(app.OpenFileOptions{
					Title:         "Import Books",
					AllowMultiple: true,
					Filters:       []app.FileFilter{{Name: "Books", Pattern: "*.epub;*.pdf;*.md;*.txt"}},
				})
				if err != nil && !errors.Is(err, app.ErrCanceled) {
					a.status = err.Error()
				} else if len(paths) > 0 {
					a.importBooks(paths)
				}
			}
			if v.Button(c, "Search   ⌘ K").Outline().Clicked() || v.Shortcut(c, v.Primary, "K") {
				a.palette.Open = true
			}
		})
		v.Row(c.Key(a.active)).FillWidth().Grow(1).MinHeight(0).Gap(16).Children(func() {
			switch a.active {
			case "map":
				a.graph.Draw(c, a.open)
			case "wiki":
				saved, err := a.wiki.Draw(c, a.ctx, a.svc, a.pages, a.busy, a.open, a.start, func(id string) { a.jump(id, true) })
				if err != nil {
					a.status = err.Error()
				} else if saved {
					a.status = "Page saved"
					a.reload()
				}
			case "reader":
				if err := a.reader.Draw(c, a.ctx, a.svc, a.books, a.open); err != nil {
					a.status = err.Error()
				}
			case "settings":
				if reloaded, msg := a.settings.Draw(c, a.svc, a.busy || a.wiki.Editing, a.start); msg != "" {
					if reloaded {
						a.engine.Provider = a.svc.Provider
						a.engine.Budget = a.svc.Budget
					}
					a.status = msg
					a.updateCounts()
				}
			}
		})
		v.Row(c).FillWidth().Gap(12).Items(v.Center).Children(func() {
			if v.Button(c, "Switch Library").Outline().Disabled(a.busy || a.wiki.Editing).Clicked() {
				dir, err := app.OpenDirectory(app.OpenDirectoryOptions{Title: "Open or Create Ardea Library"})
				if err != nil && !errors.Is(err, app.ErrCanceled) {
					a.status = err.Error()
				} else if dir != "" {
					a.switchLibrary(dir)
				}
			}
			v.Text(c, a.svc.Lib.Root).Muted().Grow(1).MinWidth(0).Ellipsis()
			v.Text(c, a.counts).Muted().MinWidth(265)
			v.Wrap(c, a.status).Width(260).Bold()
		})
		if a.palette.Open {
			a.palette.Draw(c, a.ctx, a.svc, a.pages, a.open, func(id string) { a.jump(id, true) })
		}
	})
}
