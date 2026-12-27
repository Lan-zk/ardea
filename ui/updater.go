package ui

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/ui/views"
	vapp "github.com/vivaui/viva/app"
	v "github.com/vivaui/viva/ui"
	"github.com/vivaui/viva/update"
)

// Build-time injectable version & update feed metadata (-ldflags "-X github.com/Lan-zk/ardea/ui.AppVersion=...").
var (
	AppVersion        = "0.0.0"
	AppDisplayVersion = "dev"
	AppBundleID       = "io.github.lan-zk.ardea"
	UpdateChannel     = "stable"
	UpdateCNBRepo     = "waitforit-lan/ardea"
	UpdateGitHubRepo  = "Lan-zk/ardea"
	UpdateFeedURL     = ""
	UpdatePublicKey   = "neXNr57/zScoHCxuiSewjueHCIzhGQFnntwGDxjCVSw="
	UpdateHTTPClient  *http.Client // optional signed feed HTTP client; download uses its TLS config
)

type updaterState struct {
	status         string // "idle" | "checking" | "up_to_date" | "available" | "downloading" | "installing" | "error"
	latestVersion  string
	message        string
	progress       float32
	feed           *update.Feed
	activeFeedURL  string
	sourceLabel    string
	notesURL       string
	assetName      string
	assetSize      int64
	activeAsset    update.Asset
	cancelDownload context.CancelFunc
}

type updateFeedCandidate struct {
	URL         string
	SourceLabel string
}

func inferUpdateSourceLabel(rawURL string) string {
	lower := strings.ToLower(rawURL)
	switch {
	case strings.Contains(lower, "cnb.cool"):
		return "CNB 镜像"
	case strings.Contains(lower, "github.com"):
		return "GitHub"
	default:
		return "自定义源"
	}
}

func updateFeedCandidates(source, channel, cnbRepo, githubRepo, overrideURL string) []updateFeedCandidate {
	if strings.TrimSpace(overrideURL) != "" {
		return []updateFeedCandidate{{URL: strings.TrimSpace(overrideURL), SourceLabel: inferUpdateSourceLabel(overrideURL)}}
	}
	channel = strings.TrimSpace(channel)
	if channel == "" {
		channel = UpdateChannel
	}
	var cnb, github []updateFeedCandidate
	if repo := strings.TrimSpace(cnbRepo); repo != "" {
		cnb = append(cnb, updateFeedCandidate{
			URL:         fmt.Sprintf("https://cnb.cool/%s/-/releases/download/%s-feed/latest.json", repo, channel),
			SourceLabel: "CNB 镜像",
		})
		if channel == "stable" {
			cnb = append(cnb, updateFeedCandidate{
				URL:         fmt.Sprintf("https://cnb.cool/%s/-/releases/latest/download/latest.json", repo),
				SourceLabel: "CNB 镜像",
			})
		}
	}
	if repo := strings.TrimSpace(githubRepo); repo != "" {
		github = []updateFeedCandidate{{
			URL:         fmt.Sprintf("https://github.com/%s/releases/download/%s-feed/latest.json", repo, channel),
			SourceLabel: "GitHub",
		}}
	}
	switch library.NormalizeUpdateSource(source) {
	case "cnb":
		return cnb
	case "github":
		return github
	default:
		return append(cnb, github...)
	}
}

func checkUpdateCandidates(ctx context.Context, currentVersion, channel, pubKeyB64 string, candidates []updateFeedCandidate, httpClient *http.Client) (*update.Feed, update.Asset, string, string, error) {
	var errs []string
	for _, cand := range candidates {
		client, err := newUpdateClient(currentVersion, cand.URL, channel, pubKeyB64, httpClient)
		if err != nil {
			errs = append(errs, cand.SourceLabel+": "+err.Error())
			continue
		}
		feed, err := client.Check(ctx)
		if err != nil {
			if errors.Is(err, update.ErrSignature) {
				return nil, update.Asset{}, cand.URL, cand.SourceLabel, err
			}
			errs = append(errs, cand.SourceLabel+": "+err.Error())
			continue
		}
		var asset update.Asset
		if feed != nil {
			asset, err = feed.Asset(runtime.GOOS, runtime.GOARCH)
			if err != nil {
				return nil, asset, cand.URL, cand.SourceLabel, fmt.Errorf("%s: %w", cand.SourceLabel, err)
			}
		}
		return feed, asset, cand.URL, cand.SourceLabel, nil
	}
	if len(errs) == 0 {
		return nil, update.Asset{}, "", "", errors.New("no update feed configured")
	}
	return nil, update.Asset{}, "", "", errors.New(strings.Join(errs, "; "))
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
	s := &a.m.settings
	s.AppVersion = AppVersion
	s.AppDisplayVersion = AppDisplayVersion
	s.UpdateStatus = a.m.updater.status
	s.UpdateLatest = a.m.updater.latestVersion
	s.UpdateMessage = a.m.updater.message
	s.UpdateProgress = a.m.updater.progress
	s.UpdateSourceLabel = a.m.updater.sourceLabel
	s.UpdateNotesURL = a.m.updater.notesURL
	s.UpdateAssetName = a.m.updater.assetName
	s.UpdateAssetSize = a.m.updater.assetSize
}

func (a *App) updateSource() string {
	return library.NormalizeUpdateSource(a.m.settings.UpdateSource)
}

// ShouldAutoCheckUpdates reports whether startup update checks are enabled.
func (a *App) ShouldAutoCheckUpdates() bool {
	if ds, err := library.LoadDesktopState(a.m.statePath); err == nil {
		return ds.EffectiveAutoCheckUpdates()
	}
	return true
}

// SetUpdateSource persists the preferred update source ("auto" | "cnb" | "github").
func (a *App) SetUpdateSource(source string) {
	source = library.NormalizeUpdateSource(source)
	a.m.settings.UpdateSource = source
	_ = library.SaveDesktopPrefs(a.m.statePath, func(ds *library.DesktopState) {
		ds.UpdateSource = source
	})
	a.syncUpdateToSettings()
}

// SetAutoCheckUpdates persists the startup update-check toggle; enabling it triggers a silent check while idle.
func (a *App) SetAutoCheckUpdates(enabled bool) {
	a.m.settings.AutoCheckUpdates = enabled
	_ = library.SaveDesktopPrefs(a.m.statePath, func(ds *library.DesktopState) {
		v := enabled
		ds.AutoCheckUpdates = &v
	})
	a.syncUpdateToSettings()
	if enabled && (a.m.updater.status == "idle" || a.m.updater.status == "up_to_date" || a.m.updater.status == "error") &&
		(AppVersion != "0.0.0" || os.Getenv("ARDEA_CHECK_UPDATES") == "1") {
		a.CheckForUpdatesAsync(true)
	}
}

// SkipAvailableUpdate suppresses silent notifications for the current latest version.
func (a *App) SkipAvailableUpdate() {
	ver := strings.TrimSpace(a.m.updater.latestVersion)
	if ver == "" {
		return
	}
	a.m.settings.SkippedUpdateVersion = ver
	_ = library.SaveDesktopPrefs(a.m.statePath, func(ds *library.DesktopState) {
		ds.SkippedUpdateVersion = ver
	})
	a.m.updater.status = "idle"
	a.m.updater.message = "已跳过版本 " + ver
	a.m.updater.feed = nil
	a.m.updater.notesURL = ""
	a.m.updater.assetName = ""
	a.m.updater.assetSize = 0
	a.syncUpdateToSettings()
	a.m.toasts.Show("已跳过此版本", "可在设置中重新检查更新", v.ToastInfo)
}

// CancelUpdateDownload aborts an in-flight verified archive download.
func (a *App) CancelUpdateDownload() {
	if cancel := a.m.updater.cancelDownload; cancel != nil {
		cancel()
	}
}

// OpenUpdateNotes opens the signed release notes URL in the system browser.
func (a *App) OpenUpdateNotes() {
	target := strings.TrimSpace(a.m.settings.UpdateNotesURL)
	lower := strings.ToLower(target)
	if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
		return
	}
	for _, r := range target {
		if r < 0x20 || r == 0x7f {
			return
		}
	}
	if err := vapp.OpenURL(target); err != nil {
		a.m.toasts.Show("打开更新日志失败", views.TruncateLabel(err.Error(), 40), v.ToastError)
	}
}

// CheckForUpdatesAsync checks the signed release feed in the background.
func (a *App) CheckForUpdatesAsync(silent bool) {
	if a.m.updater.status == "checking" || a.m.updater.status == "downloading" || a.m.updater.status == "installing" {
		return
	}
	a.m.updater.status = "checking"
	a.m.updater.message = "正在检查更新..."
	a.m.updater.progress = 0
	source := a.updateSource()
	a.syncUpdateToSettings()

	go func() {
		candidates := updateFeedCandidates(source, UpdateChannel, UpdateCNBRepo, UpdateGitHubRepo, UpdateFeedURL)
		feed, asset, feedURL, sourceLabel, err := checkUpdateCandidates(context.Background(), AppVersion, UpdateChannel, UpdatePublicKey, candidates, UpdateHTTPClient)
		a.post(func() {
			if a.isClosed() {
				return
			}
			if err != nil {
				a.m.updater.status = "error"
				a.m.updater.message = err.Error()
				a.syncUpdateToSettings()
				if !silent {
					a.m.toasts.Show("检查更新失败", views.TruncateLabel(err.Error(), 40), v.ToastError)
				}
				return
			}
			a.m.updater.activeFeedURL = feedURL
			a.m.updater.sourceLabel = sourceLabel
			if silent {
				skipped := strings.TrimSpace(a.m.settings.SkippedUpdateVersion)
				if feed != nil && skipped != "" && skipped == feed.Latest.Version {
					a.m.updater.status = "idle"
					a.m.updater.message = "已跳过版本 " + skipped
					a.syncUpdateToSettings()
					return
				}
				if feed == nil {
					a.m.updater.status = "idle"
					a.m.updater.message = ""
					a.syncUpdateToSettings()
					return
				}
			}
			if feed == nil {
				a.m.updater.status = "up_to_date"
				a.m.updater.feed = nil
				a.m.updater.latestVersion = AppVersion
				a.m.updater.message = "已是最新版本 (" + AppDisplayVersion + ")"
				a.m.updater.notesURL = ""
				a.m.updater.assetName = ""
				a.m.updater.assetSize = 0
				a.syncUpdateToSettings()
				if !silent {
					a.m.toasts.Show("已是最新版本", AppDisplayVersion, v.ToastSuccess)
				}
				return
			}
			a.m.updater.status = "available"
			a.m.updater.feed = feed
			a.m.updater.activeAsset = asset
			a.m.updater.latestVersion = feed.Latest.Version
			a.m.updater.message = fmt.Sprintf("发现新版本 %s（当前 %s）", feed.Latest.Version, AppDisplayVersion)
			a.m.updater.notesURL = strings.TrimSpace(feed.Latest.NotesURL)
			a.m.updater.assetName = filepath.Base(asset.URL)
			a.m.updater.assetSize = asset.Size
			a.syncUpdateToSettings()
			a.m.toasts.Show("发现新版本 v"+feed.Latest.Version, "可在设置 → 通用与外观中一键更新", v.ToastInfo)
		})
	}()
}

// DownloadAndInstallUpdateAsync downloads the verified archive for the current OS/arch and launches the platform installer.
func (a *App) downloadHTTPClient() *http.Client {
	if UpdateHTTPClient == nil {
		return nil
	}
	return &http.Client{Transport: UpdateHTTPClient.Transport}
}

func (a *App) DownloadAndInstallUpdateAsync() {
	feed := a.m.updater.feed
	if feed == nil {
		return
	}
	if a.m.updater.status == "downloading" || a.m.updater.status == "installing" {
		return
	}
	asset := a.m.updater.activeAsset
	version := a.m.updater.latestVersion

	a.m.updater.status = "downloading"
	a.m.updater.progress = 0
	a.m.updater.message = "正在下载安装包..."
	a.syncUpdateToSettings()

	go func() {
		feedURL := a.m.updater.activeFeedURL
		if strings.TrimSpace(feedURL) == "" {
			feedURL = UpdateFeedURL
		}
		client, err := newUpdateClient(AppVersion, feedURL, UpdateChannel, UpdatePublicKey, a.downloadHTTPClient())
		if err != nil {
			a.post(func() {
				a.m.updater.cancelDownload = nil
				a.m.updater.status = "error"
				a.m.updater.message = err.Error()
				a.syncUpdateToSettings()
			})
			return
		}
		cacheRoot := strings.TrimSpace(os.Getenv("XDG_CACHE_HOME"))
		if cacheRoot == "" {
			var err error
			cacheRoot, err = os.UserCacheDir()
			if err != nil || cacheRoot == "" {
				cacheRoot = os.TempDir()
			}
		}
		downloadDir := filepath.Join(cacheRoot, "ardea", "updates")
		_ = os.MkdirAll(downloadDir, 0o755)

		ctx, cancel := context.WithCancel(context.Background())
		a.post(func() { a.m.updater.cancelDownload = cancel })
		defer cancel()

		archive, err := client.Download(ctx, asset, downloadDir, func(done, total int64) {
			if total <= 0 {
				return
			}
			frac := float32(done) / float32(total)
			a.post(func() {
				if a.isClosed() {
					return
				}
				a.m.updater.progress = frac
				a.m.updater.message = fmt.Sprintf("正在下载 %.0f%%...", frac*100)
				a.syncUpdateToSettings()
			})
		})
		if err != nil {
			a.post(func() {
				a.m.updater.cancelDownload = nil
				if errors.Is(err, context.Canceled) {
					a.m.updater.status = "available"
					a.m.updater.progress = 0
					a.m.updater.message = "已取消下载"
					a.syncUpdateToSettings()
					return
				}
				a.m.updater.status = "error"
				a.m.updater.message = "下载或校验失败：" + err.Error()
				a.syncUpdateToSettings()
				a.m.toasts.Show("更新下载失败", views.TruncateLabel(err.Error(), 40), v.ToastError)
			})
			return
		}

		a.post(func() {
			if a.isClosed() {
				return
			}
			a.m.updater.cancelDownload = nil
			a.m.updater.status = "installing"
			a.m.updater.progress = 1
			a.m.updater.message = "校验通过，正在准备安装并重启..."
			a.syncUpdateToSettings()
		})

		quit := func() {
			done := make(chan struct{})
			a.post(func() {
				defer close(done)
				if a.quitFn != nil {
					a.quitFn()
					return
				}
				os.Exit(0)
			})
			<-done
		}

		if err := update.Install(update.InstallOptions{
			Artifact: archive,
			Asset:    asset,
			Version:  version,
			App:      AppBundleID,
			Args:     os.Args[1:],
		}, quit); err != nil {
			a.post(func() {
				if a.isClosed() {
					return
				}
				a.m.updater.status = "error"
				a.m.updater.message = "安装更新失败：" + err.Error()
				a.syncUpdateToSettings()
				a.m.toasts.Show("安装更新失败", views.TruncateLabel(err.Error(), 40), v.ToastError)
			})
		}
	}()
}
