package main

import (
	"flag"
	"log"
	"os"
	"path/filepath"
	"runtime"

	"github.com/Lan-zk/ardea/internal/buildinfo"
	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/pipeline"
	"github.com/Lan-zk/ardea/internal/service"
	"github.com/Lan-zk/ardea/ui"
	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

func init() {
	// Keep the main goroutine pinned to macOS Thread 0 (com.apple.main-thread)
	// before any SQLite/Bleve/HTTP startup I/O can migrate it to a worker thread.
	runtime.LockOSThread()
}

// defaultDevLibrary can be injected at build time (-ldflags "-X main.defaultDevLibrary=...")
// so launching Ardea Dev.app directly opens the ready-to-test library.
var defaultDevLibrary string

func main() {
	var dir string
	flag.StringVar(&dir, "library", "", "library directory (defaults to last opened or dev library)")
	flag.StringVar(&dir, "L", "", "library directory (defaults to last opened or dev library)")
	flag.Parse()
	if err := run(dir); err != nil {
		log.Fatal(err)
	}
}

func resolveDevFallback() string {
	if defaultDevLibrary != "" {
		return defaultDevLibrary
	}
	if !buildinfo.Development {
		return ""
	}
	if env := os.Getenv("ARDEA_DEV_LIBRARY"); env != "" {
		return env
	}
	if info, err := os.Stat(filepath.Join("test-lib", "ardea.toml")); err == nil && !info.IsDir() {
		if abs, err := filepath.Abs("test-lib"); err == nil {
			return abs
		}
		return "test-lib"
	}
	return ""
}

func run(dir string) error {
	resolved, err := library.ResolveDesktopLibrary(dir, resolveDevFallback(), "")
	if err != nil {
		return err
	}
	s, err := service.Open(resolved)
	if err != nil {
		return err
	}
	e := pipeline.NewEngine(s.Lib, s.Meta, s.Lexical, s.Provider, s.Budget)
	a := ui.NewApp(s, e)
	defer a.Close()

	return app.RunApplication(func(application *app.Application) error {
		a.SetQuitFunc(application.Quit)
		if _, err := application.OpenWindow(a.Config(), &gfx.Canvas{}); err != nil {
			return err
		}
		if buildinfo.DockBadge != "" {
			application.SetDockBadge(buildinfo.DockBadge)
		}
		log.Printf("ardea-desktop: started (version=%s, dev=%v, library=%s)", ui.AppDisplayVersion, buildinfo.Development, resolved)
		if a.ShouldAutoCheckUpdates() && (ui.AppVersion != "0.0.0" || os.Getenv("ARDEA_CHECK_UPDATES") == "1") {
			a.CheckForUpdatesAsync(true)
		}
		return nil
	})
}
