package ui

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"runtime"
	"testing"

	"github.com/vivaui/viva/update"
)

func testUpdateFormat() (string, string) {
	if runtime.GOOS == "linux" {
		return update.FormatTarGz, ".tar.gz"
	}
	return update.FormatZIP, ".zip"
}

func TestNewUpdateClientChecksSignedFeed(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	pubB64 := base64.StdEncoding.EncodeToString(pub)
	fmtKind, ext := testUpdateFormat()

	var srvURL string
	feed := update.Feed{
		Schema:  update.SchemaVersion,
		App:     AppBundleID,
		Channel: "alpha",
		Latest: update.Release{
			Version: "0.0.2",
			Assets: []update.Asset{
				{
					OS:     runtime.GOOS,
					Arch:   runtime.GOARCH,
					Format: fmtKind,
					URL:    "https://example.com/ardea" + ext,
					Size:   1024,
					SHA256: "0000000000000000000000000000000000000000000000000000000000000000",
				},
			},
		},
	}
	feedBytes, err := json.Marshal(feed)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	sigB64, err := update.Sign(feedBytes, priv)
	if err != nil {
		t.Fatalf("update.Sign: %v", err)
	}

	tampered := false
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest.json":
			_, _ = w.Write(feedBytes)
		case "/latest.json.sig":
			if tampered {
				_, _ = w.Write([]byte("AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=="))
				return
			}
			_, _ = w.Write([]byte(sigB64))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL + "/latest.json"

	// 1. Newer feed returns release.
	c1, err := newUpdateClient("0.0.1", srvURL, "alpha", pubB64, srv.Client())
	if err != nil {
		t.Fatalf("newUpdateClient: %v", err)
	}
	got, err := c1.Check(context.Background())
	if err != nil {
		t.Fatalf("Check newer: %v", err)
	}
	if got == nil || got.Latest.Version != "0.0.2" {
		t.Fatalf("expected version 0.0.2, got %+v", got)
	}
	if _, err := got.Asset(runtime.GOOS, runtime.GOARCH); err != nil {
		t.Fatalf("expected asset for %s/%s: %v", runtime.GOOS, runtime.GOARCH, err)
	}

	// 2. Same version returns (nil, nil).
	c2, err := newUpdateClient("0.0.2", srvURL, "alpha", pubB64, srv.Client())
	if err != nil {
		t.Fatalf("newUpdateClient same: %v", err)
	}
	got2, err := c2.Check(context.Background())
	if err != nil || got2 != nil {
		t.Fatalf("expected (nil, nil) for current version, got (%+v, %v)", got2, err)
	}

	// 3. Tampered signature is rejected with ErrSignature.
	tampered = true
	if _, err := c1.Check(context.Background()); !errors.Is(err, update.ErrSignature) {
		t.Fatalf("expected ErrSignature on tampered sig, got %v", err)
	}
}
