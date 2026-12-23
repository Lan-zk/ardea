package ui

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	v "github.com/vivaui/viva/ui"
)

func (a *App) titlebarInsets() (leading, trailing float32) {
	if a.titlebarInsetsFn != nil {
		return a.titlebarInsetsFn()
	}
	return v.TitlebarInsets()
}

// WindowControlsStyle styles the minimize, maximize, and close buttons Viva
// draws in the top-right corner on Windows and Linux so they follow Light/Dark
// theme changes and expose localized accessibility labels.
func (a *App) WindowControlsStyle() app.WindowControlsStyle {
	tok := a.m.tok
	return app.WindowControlsStyle{
		Foreground:      tok.Text,
		Hover:           tok.Hover,
		Pressed:         tok.Active,
		Close:           tok.Red,
		CloseForeground: gfx.RGB(255, 255, 255),
		Minimize:        "最小化",
		Maximize:        "最大化",
		Restore:         "还原",
		CloseName:       "关闭",
	}
}

// ClearColor returns the initial and live window clear color matching the active theme.
func (a *App) ClearColor() app.Color {
	c := a.m.tok.Bg
	return app.Color{
		Red:   float64(c.Red),
		Green: float64(c.Green),
		Blue:  float64(c.Blue),
		Alpha: 1,
	}
}

// WindowBorderColor returns the live Windows 11 window border color matching the theme.
func (a *App) WindowBorderColor() app.Color {
	c := a.m.tok.Border
	return app.Color{
		Red:   float64(c.Red),
		Green: float64(c.Green),
		Blue:  float64(c.Blue),
		Alpha: 1,
	}
}

func revealPathInFileManager(target string) error {
	target = strings.TrimSpace(target)
	if target == "" {
		return fmt.Errorf("empty path")
	}
	info, err := os.Stat(target)
	if err != nil {
		return err
	}
	switch runtime.GOOS {
	case "darwin":
		if info.IsDir() {
			return exec.Command("open", target).Start()
		}
		return exec.Command("open", "-R", target).Start()
	case "windows":
		if info.IsDir() {
			return exec.Command("explorer", target).Start()
		}
		return exec.Command("explorer", "/select,"+target).Start()
	default:
		dir := target
		if !info.IsDir() {
			dir = filepath.Dir(target)
		}
		return exec.Command("xdg-open", dir).Start()
	}
}

func (a *App) revealPath(target string) {
	fn := a.revealPathFn
	if fn == nil {
		fn = revealPathInFileManager
	}
	if err := fn(target); err != nil {
		a.m.status = "打开目录失败：" + err.Error()
		a.m.toasts.Show("打开目录失败", err.Error(), v.ToastError)
	}
}
