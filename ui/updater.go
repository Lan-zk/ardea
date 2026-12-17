package ui

import (
	"context"
	"crypto/ed25519"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/Lan-zk/ardea/ui/views"
	v "github.com/vivaui/viva/ui"
	"github.com/vivaui/viva/update"
)

// Build-time injectable version & update feed metadata (-ldflags "-X github.com/Lan-zk/ardea/ui.AppVersion=...").
var (
	AppVersion        = "0.0.0"
	AppDisplayVersion = "dev"
	AppBundleID       = "io.github.lan-zk.ardea"
	UpdateChannel     = "alpha"
	UpdateFeedURL     = "https://github.com/Lan-zk/ardea/releases/download/alpha-feed/latest.json"
	UpdatePublicKey   = "neXNr57/zScoHCxuiSewjueHCIzhGQFnntwGDxjCVSw="
)

type updaterState struct {
	status        string // "idle" | "checking" | "up_to_date" | "available" | "downloading" | "installing" | "error"
	latestVersion string
	message       string
	progress      float32
	feed          *update.Feed
}

func newUpdateClient(currentVersion, feedURL, channel, pubKeyB64 string, httpClient *http.Client) (*update.Client, error) {
	pubKey, err := update.ParsePublicKey(strings.TrimSpace(pubKeyB64))
	if err != nil {
		return nil, fmt.Errorf("parse update public key: %w", err)
	}
	return update.New(update.Config{
		FeedURL:    strings.TrimSpace(feedURL),
		PublicKeys: []ed25519.PublicKey{pubKey},
		App:        AppBundleID,
		Channel:    strings.TrimSpace(channel),
		Current:    strings.TrimSpace(currentVersion),
		HTTP:       httpClient,
	})
}

// SetQuitFunc registers the application quit callback used when installing an update.
func (a *App) SetQuitFunc(fn func()) {
	a.quitFn = fn
}

func (a *App) syncUpdateToSettings() {
	a.m.settings.AppVersion = AppVersion
	a.m.settings.AppDisplayVersion = AppDisplayVersion
	a.m.settings.UpdateStatus = a.m.updater.status
	a.m.settings.UpdateLatest = a.m.updater.latestVersion
	a.m.settings.UpdateMessage = a.m.updater.message
	a.m.settings.UpdateProgress = a.m.updater.progress
}

// CheckForUpdatesAsync checks the signed release feed in the background.
func (a *App) CheckForUpdatesAsync(silent bool) {
	if a.m.updater.status == "checking" || a.m.updater.status == "downloading" || a.m.updater.status == "installing" {
		return
	}
	a.m.updater.status = "checking"
	a.m.updater.message = "正在检查更新..."
	a.m.updater.progress = 0
	a.syncUpdateToSettings()

	go func() {
		client, err := newUpdateClient(AppVersion, UpdateFeedURL, UpdateChannel, UpdatePublicKey, nil)
		if err != nil {
			a.post(func() {
				a.m.updater.status = "error"
				a.m.updater.message = err.Error()
				a.syncUpdateToSettings()
				if !silent {
					a.m.toasts.Show("检查更新失败", views.TruncateLabel(err.Error(), 40), v.ToastError)
				}
			})
			return
		}
		feed, err := client.Check(context.Background())
		a.post(func() {
			if err != nil {
				a.m.updater.status = "error"
				a.m.updater.message = err.Error()
				a.syncUpdateToSettings()
				if !silent {
					a.m.toasts.Show("检查更新失败", views.TruncateLabel(err.Error(), 40), v.ToastError)
				}
				return
			}
			if feed == nil {
				a.m.updater.status = "up_to_date"
				a.m.updater.feed = nil
				a.m.updater.latestVersion = AppVersion
				a.m.updater.message = "已是最新版本 (" + AppDisplayVersion + ")"
				a.syncUpdateToSettings()
				if !silent {
					a.m.toasts.Show("已是最新版本", AppDisplayVersion, v.ToastSuccess)
				}
				return
			}
			a.m.updater.status = "available"
			a.m.updater.feed = feed
			a.m.updater.latestVersion = feed.Latest.Version
			a.m.updater.message = fmt.Sprintf("发现新版本 %s（当前 %s）", feed.Latest.Version, AppDisplayVersion)
			a.syncUpdateToSettings()
			a.m.toasts.Show("发现新版本 v"+feed.Latest.Version, "可在设置 → 通用与外观中一键更新", v.ToastInfo)
		})
	}()
}

// DownloadAndInstallUpdateAsync downloads the verified archive for the current OS/arch and launches the platform installer.
func (a *App) DownloadAndInstallUpdateAsync() {
	feed := a.m.updater.feed
	if feed == nil {
		return
	}
	if a.m.updater.status == "downloading" || a.m.updater.status == "installing" {
		return
	}
	asset, err := feed.Asset(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		a.m.updater.status = "error"
		a.m.updater.message = fmt.Sprintf("当前平台 (%s/%s) 暂无可用安装包：%v", runtime.GOOS, runtime.GOARCH, err)
		a.syncUpdateToSettings()
		a.m.toasts.Show("无法更新", views.TruncateLabel(a.m.updater.message, 40), v.ToastError)
		return
	}

	a.m.updater.status = "downloading"
	a.m.updater.progress = 0
	a.m.updater.message = "正在下载安装包..."
	a.syncUpdateToSettings()

	go func() {
		client, err := newUpdateClient(AppVersion, UpdateFeedURL, UpdateChannel, UpdatePublicKey, nil)
		if err != nil {
			a.post(func() {
				a.m.updater.status = "error"
				a.m.updater.message = err.Error()
				a.syncUpdateToSettings()
			})
			return
		}
		cacheRoot, err := os.UserCacheDir()
		if err != nil || strings.TrimSpace(cacheRoot) == "" {
			cacheRoot = os.TempDir()
		}
		downloadDir := filepath.Join(cacheRoot, "ardea", "updates")
		_ = os.MkdirAll(downloadDir, 0o755)

		archive, err := client.Download(context.Background(), asset, downloadDir, func(done, total int64) {
			if total <= 0 {
				return
			}
			frac := float32(done) / float32(total)
			a.post(func() {
				a.m.updater.progress = frac
				a.m.updater.message = fmt.Sprintf("正在下载 %.0f%%...", frac*100)
				a.syncUpdateToSettings()
			})
		})
		if err != nil {
			a.post(func() {
				a.m.updater.status = "error"
				a.m.updater.message = "下载或校验失败：" + err.Error()
				a.syncUpdateToSettings()
				a.m.toasts.Show("更新下载失败", views.TruncateLabel(err.Error(), 40), v.ToastError)
			})
			return
		}

		a.post(func() {
			a.m.updater.status = "installing"
			a.m.updater.progress = 1
			a.m.updater.message = "校验通过，正在准备安装并重启..."
			a.syncUpdateToSettings()
		})

		quit := func() {
			a.post(func() {
				if a.quitFn != nil {
					a.quitFn()
					return
				}
				os.Exit(0)
			})
		}

		if err := update.Install(update.InstallOptions{
			Artifact: archive,
			Asset:    asset,
			Version:  feed.Latest.Version,
			App:      AppBundleID,
			Args:     os.Args[1:],
			Progress: func(step string) {
				a.post(func() {
					a.m.updater.message = step
					a.syncUpdateToSettings()
				})
			},
		}, quit); err != nil {
			a.post(func() {
				a.m.updater.status = "error"
				a.m.updater.message = "安装更新失败：" + err.Error()
				a.syncUpdateToSettings()
				a.m.toasts.Show("安装更新失败", views.TruncateLabel(err.Error(), 40), v.ToastError)
			})
		}
	}()
}
