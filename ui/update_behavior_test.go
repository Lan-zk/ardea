package ui

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/vivaui/viva/update"
)

type signedUpdateFeed struct {
	version string
	pubB64  string
	priv    ed25519.PrivateKey
	body    []byte
	sig     string
	asset   update.Asset
	archive []byte
}

func newSignedUpdateFeed(t *testing.T, version, channel, archiveName string) *signedUpdateFeed {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	archive := []byte("ardea-test-archive-" + version)
	sum := sha256.Sum256(archive)
	fmtKind, ext := testUpdateFormat()
	if strings.HasSuffix(archiveName, ".zip") {
		archiveName = strings.TrimSuffix(archiveName, ".zip") + ext
	}
	feed := update.Feed{
		Schema:  update.SchemaVersion,
		App:     AppBundleID,
		Channel: channel,
		Latest: update.Release{
			Version:  version,
			NotesURL: "https://example.com/releases/" + version,
			Assets: []update.Asset{{
				OS:     runtime.GOOS,
				Arch:   runtime.GOARCH,
				Format: fmtKind,
				URL:    "https://example.com/" + archiveName,
				Size:   int64(len(archive)),
				SHA256: hex.EncodeToString(sum[:]),
			}},
		},
	}
	body, err := json.Marshal(feed)
	if err != nil {
		t.Fatal(err)
	}
	sig, err := update.Sign(body, priv)
	if err != nil {
		t.Fatal(err)
	}
	return &signedUpdateFeed{
		version: version,
		pubB64:  base64.StdEncoding.EncodeToString(pub),
		priv:    priv,
		body:    body,
		sig:     sig,
		asset:   feed.Latest.Assets[0],
		archive: archive,
	}
}

func (f *signedUpdateFeed) handler(t *testing.T, onFeed func()) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest.json":
			if onFeed != nil {
				onFeed()
			}
			_, _ = w.Write(f.body)
		case "/latest.json.sig":
			_, _ = w.Write([]byte(f.sig))
		case "/" + filepath.Base(f.asset.URL):
			_, _ = w.Write(f.archive)
		default:
			http.NotFound(w, r)
		}
	}
}

func (f *signedUpdateFeed) serve(t *testing.T, onFeed func()) *httptest.Server {
	t.Helper()
	srv := httptest.NewTLSServer(f.handler(t, onFeed))
	t.Cleanup(srv.Close)
	return srv
}

func setTestUpdateEnv(t *testing.T, pubB64, channel string, servers map[string]string) {
	t.Helper()
	prevVersion, prevDisplay, prevChannel, prevKey, prevCNB, prevGH := AppVersion, AppDisplayVersion, UpdateChannel, UpdatePublicKey, UpdateCNBRepo, UpdateGitHubRepo
	prevFeed := UpdateFeedURL
	AppVersion = "0.1.0"
	AppDisplayVersion = "0.1.0"
	UpdateChannel = channel
	UpdatePublicKey = pubB64
	UpdateCNBRepo = "waitforit-lan/ardea"
	UpdateGitHubRepo = "Lan-zk/ardea"
	UpdateFeedURL = ""
	t.Cleanup(func() {
		AppVersion, AppDisplayVersion, UpdateChannel, UpdatePublicKey, UpdateCNBRepo, UpdateGitHubRepo, UpdateFeedURL = prevVersion, prevDisplay, prevChannel, prevKey, prevCNB, prevGH, prevFeed
	})
	UpdateHTTPClient = &http.Client{
		Transport: &hostRewriteTransport{hosts: servers, insecure: true},
		Timeout:   5 * time.Second,
	}
	t.Cleanup(func() { UpdateHTTPClient = nil })
}

type insecureTestTransport struct{ base *http.Transport }

func (tr insecureTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := tr.base.Clone()
	clone.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} // local httptest TLS server only
	clone.Proxy = nil
	return clone.RoundTrip(req)
}

type hostRewriteTransport struct {
	hosts    map[string]string
	insecure bool
}

func (tr *hostRewriteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.Host = ""
	if target, ok := tr.hosts[req.URL.Host]; ok {
		clone.URL.Scheme = "https"
		clone.URL.Host = target
		switch {
		case strings.HasSuffix(req.URL.Path, ".json"):
			clone.URL.Path = "/latest.json"
		case strings.HasSuffix(req.URL.Path, ".sig"):
			clone.URL.Path = "/latest.json.sig"
		default:
			clone.URL.Path = "/" + path.Base(req.URL.Path)
		}
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if tr.insecure {
		transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} // test TLS servers only
	}
	transport.Proxy = nil
	return transport.RoundTrip(clone)
}

func waitUpdateStatus(t *testing.T, a *App, want string) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		a.onWake()
		a.mu.Lock()
		status := a.m.updater.status
		a.mu.Unlock()
		if status == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("update status = %q, want %q (message: %s)", a.m.settings.UpdateStatus, want, a.m.settings.UpdateMessage)
}

func TestCheckUpdateCandidatesAutoCNBFirstGitHubFallback(t *testing.T) {
	channel := "stable"
	feed := newSignedUpdateFeed(t, "0.2.0", channel, "ardea-0.2.0.zip")
	cnb := feed.serve(t, nil)
	github := feed.serve(t, nil)
	UpdateHTTPClient = &http.Client{Transport: insecureTestTransport{base: http.DefaultTransport.(*http.Transport).Clone()}}
	t.Cleanup(func() { UpdateHTTPClient = nil })
	cnb.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "temporarily unavailable", http.StatusInternalServerError)
	})
	var ghHits atomic.Int32
	github.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ghHits.Add(1)
		feed.handler(t, nil)(w, r)
	})
	setTestUpdateEnv(t, feed.pubB64, channel, map[string]string{
		"cnb.cool":   strings.TrimPrefix(cnb.URL, "https://"),
		"github.com": strings.TrimPrefix(github.URL, "https://"),
	})

	cands := updateFeedCandidates("auto", channel, UpdateCNBRepo, UpdateGitHubRepo, "")
	if len(cands) != 3 || !strings.Contains(cands[0].URL, "cnb.cool") || !strings.Contains(cands[2].URL, "github.com") {
		t.Fatalf("unexpected candidates: %+v", cands)
	}
	got, asset, url, label, err := checkUpdateCandidates(context.Background(), "0.1.0", channel, feed.pubB64, cands, UpdateHTTPClient)
	if err != nil || got == nil || got.Latest.Version != "0.2.0" || asset.Size == 0 || !strings.Contains(url, "github.com") || label != "GitHub" {
		t.Fatalf("fallback failed: feed=%+v asset=%+v url=%q label=%q err=%v", got, asset, url, label, err)
	}
	if ghHits.Load() < 2 {
		t.Fatalf("expected GitHub feed+sig, got %d requests", ghHits.Load())
	}
}

func TestCheckUpdateCandidatesCNBHealthyShortCircuits(t *testing.T) {
	channel := "stable"
	feed := newSignedUpdateFeed(t, "0.2.0", channel, "ardea-0.2.0.zip")
	var ghHits atomic.Int32
	cnb := feed.serve(t, nil)
	github := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ghHits.Add(1)
		http.NotFound(w, r)
	}))
	defer github.Close()
	UpdateHTTPClient = &http.Client{Transport: insecureTestTransport{base: http.DefaultTransport.(*http.Transport).Clone()}}
	t.Cleanup(func() { UpdateHTTPClient = nil })
	setTestUpdateEnv(t, feed.pubB64, channel, map[string]string{
		"cnb.cool":   strings.TrimPrefix(cnb.URL, "https://"),
		"github.com": strings.TrimPrefix(github.URL, "https://"),
	})

	cands := updateFeedCandidates("auto", channel, UpdateCNBRepo, UpdateGitHubRepo, "")
	got, _, url, label, err := checkUpdateCandidates(context.Background(), "0.1.0", channel, feed.pubB64, cands, UpdateHTTPClient)
	if err != nil || got == nil || got.Latest.Version != "0.2.0" || !strings.Contains(url, "cnb.cool") || label != "CNB 镜像" {
		t.Fatalf("expected CNB first success: feed=%+v url=%q label=%q err=%v", got, url, label, err)
	}
	if ghHits.Load() != 0 {
		t.Fatalf("expected GitHub untouched, got %d requests", ghHits.Load())
	}

	// Up-to-date CNB feed (nil feed, nil error) also short-circuits.
	upToDate := newSignedUpdateFeed(t, "0.1.0", channel, "ardea-0.1.0.zip")
	cnb.Config.Handler = upToDate.handler(t, nil)
	got, _, _, _, err = checkUpdateCandidates(context.Background(), "0.1.0", channel, upToDate.pubB64, cands, UpdateHTTPClient)
	if err != nil || got != nil {
		t.Fatalf("expected up-to-date short-circuit (nil, nil), got (%+v, %v)", got, err)
	}
	if ghHits.Load() != 0 {
		t.Fatalf("expected GitHub untouched on up-to-date, got %d requests", ghHits.Load())
	}
}

func TestUpdateFeedCandidatesSingleSources(t *testing.T) {
	auto := updateFeedCandidates("auto", "stable", "cnb/repo", "gh/repo", "")
	if len(auto) != 3 {
		t.Fatalf("auto candidates = %+v", auto)
	}
	cnb := updateFeedCandidates("cnb", "stable", "cnb/repo", "gh/repo", "")
	if len(cnb) != 2 || strings.Contains(cnb[0].URL, "github.com") {
		t.Fatalf("cnb candidates = %+v", cnb)
	}
	gh := updateFeedCandidates("github", "stable", "cnb/repo", "gh/repo", "")
	if len(gh) != 1 || !strings.Contains(gh[0].URL, "github.com") {
		t.Fatalf("github candidates = %+v", gh)
	}
	override := updateFeedCandidates("cnb", "stable", "cnb/repo", "gh/repo", "https://example.org/latest.json")
	if len(override) != 1 || override[0].URL != "https://example.org/latest.json" {
		t.Fatalf("override candidates = %+v", override)
	}
}

func TestCheckUpdateCandidatesRejectsTamperedSignature(t *testing.T) {
	feed := newSignedUpdateFeed(t, "0.2.0", "stable", "ardea-0.2.0.zip")
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/latest.json" {
			_, _ = w.Write(feed.body)
			return
		}
		_, _ = w.Write([]byte(base64.StdEncoding.EncodeToString(make([]byte, ed25519.SignatureSize))))
	}))
	defer srv.Close()
	setTestUpdateEnv(t, feed.pubB64, "stable", map[string]string{
		"cnb.cool": strings.TrimPrefix(srv.URL, "https://"),
	})
	cands := []updateFeedCandidate{{URL: srv.URL + "/latest.json", SourceLabel: "CNB 镜像"}}
	_, _, _, _, err := checkUpdateCandidates(context.Background(), "0.1.0", "stable", feed.pubB64, cands, UpdateHTTPClient)
	if !errors.Is(err, update.ErrSignature) {
		t.Fatalf("expected ErrSignature, got %v", err)
	}
}

func TestCheckForUpdatesAsyncDualSourceAndSkippedVersion(t *testing.T) {
	a, _ := setupTestDesktopApp(t)
	channel := "stable"
	feed := newSignedUpdateFeed(t, "0.2.0", channel, "ardea-0.2.0.zip")
	cnb := feed.serve(t, nil)
	github := feed.serve(t, nil)
	UpdateHTTPClient = &http.Client{Transport: insecureTestTransport{base: http.DefaultTransport.(*http.Transport).Clone()}}
	t.Cleanup(func() { UpdateHTTPClient = nil })
	setTestUpdateEnv(t, feed.pubB64, channel, map[string]string{
		"cnb.cool":   strings.TrimPrefix(cnb.URL, "https://"),
		"github.com": strings.TrimPrefix(github.URL, "https://"),
	})
	var cnbHits atomic.Int32
	cnb.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cnbHits.Add(1)
		http.Error(w, "down", http.StatusNotFound)
	})

	a.SetUpdateSource("auto")
	a.CheckForUpdatesAsync(true)
	waitUpdateStatus(t, a, "available")
	if a.m.settings.UpdateLatest != "0.2.0" || a.m.settings.UpdateSourceLabel != "GitHub" || a.m.settings.UpdateNotesURL != feed.bodyReleaseNotes() {
		t.Fatalf("unexpected update state: %+v", a.m.settings)
	}
	if cnbHits.Load() == 0 {
		t.Fatal("CNB mirror was never tried")
	}

	// Manual skip persists and suppresses silent checks for the same version.
	a.SkipAvailableUpdate()
	state, err := library.LoadDesktopState(a.m.statePath)
	if err != nil || state.SkippedUpdateVersion != "0.2.0" {
		t.Fatalf("skip not persisted: %+v %v", state, err)
	}
	a.m.updater.status = "idle"
	a.CheckForUpdatesAsync(true)
	waitUpdateStatus(t, a, "idle")
	if a.m.settings.UpdateMessage != "已跳过版本 0.2.0" {
		t.Fatalf("expected silent suppression, got %q", a.m.settings.UpdateMessage)
	}

	// Manual check must still report the available update.
	a.CheckForUpdatesAsync(false)
	waitUpdateStatus(t, a, "available")
}

func (f *signedUpdateFeed) bodyReleaseNotes() string {
	var feed update.Feed
	_ = json.Unmarshal(f.body, &feed)
	return feed.Latest.NotesURL
}

func TestDownloadAndInstallUpdateCancel(t *testing.T) {
	a, _ := setupTestDesktopApp(t)
	channel := "stable"
	feed := newSignedUpdateFeed(t, "0.2.0", channel, "ardea-0.2.0.zip")
	srvDone := make(chan struct{})
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/latest.json" {
			_, _ = w.Write(feed.body)
			return
		}
		if r.URL.Path == "/latest.json.sig" {
			_, _ = w.Write([]byte(feed.sig))
			return
		}
		w.Header().Set("Content-Length", "99999")
		_, _ = w.Write(feed.archive[:8])
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		select {
		case <-r.Context().Done():
		case <-srvDone:
		case <-time.After(30 * time.Second):
		}
	}))
	defer func() { close(srvDone); srv.Close() }()
	dir := t.TempDir()

	UpdateHTTPClient = &http.Client{Transport: insecureTestTransport{base: http.DefaultTransport.(*http.Transport).Clone()}}
	t.Cleanup(func() { UpdateHTTPClient = nil })
	cands := []updateFeedCandidate{{URL: srv.URL + "/latest.json", SourceLabel: "CNB 镜像"}}
	f, asset, url, label, err := checkUpdateCandidates(context.Background(), "0.1.0", channel, feed.pubB64, cands, UpdateHTTPClient)
	if err != nil || f == nil {
		t.Fatalf("checkUpdateCandidates: %v", err)
	}
	asset.URL = srv.URL + "/" + filepath.Base(asset.URL)
	UpdateFeedURL = url
	t.Cleanup(func() { UpdateFeedURL = "" })
	t.Setenv("XDG_CACHE_HOME", dir)

	a.m.updater.feed = f
	a.m.updater.activeAsset = asset
	a.m.updater.activeFeedURL = url
	a.m.updater.sourceLabel = label
	a.m.updater.latestVersion = f.Latest.Version
	a.m.updater.status = "available"
	a.syncUpdateToSettings()

	a.DownloadAndInstallUpdateAsync()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		a.onWake()
		a.mu.Lock()
		cancel := a.m.updater.cancelDownload
		a.mu.Unlock()
		if cancel != nil {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	a.onWake()
	a.CancelUpdateDownload()
	waitUpdateStatus(t, a, "available")
	if a.m.settings.UpdateMessage != "已取消下载" {
		t.Fatalf("expected cancelled message, got %q", a.m.settings.UpdateMessage)
	}
	_ = os.RemoveAll(filepath.Join(dir, "ardea", "updates"))
}
