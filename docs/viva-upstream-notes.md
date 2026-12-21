# Ardea desktop and Viva v0.6.0

> 历史基线记录：本文基于早期 Viva `v0.6.0` 撰写；当前项目不锁定旧版本、默认跟进最新 Viva（具体版本以 `go.mod` 为准）。文末的 macOS `runtime.LockOSThread()` 机制说明仍然有效。

## Versioned API

The local building-with-viva guide describes a separate flex package and a ui.Tree identity registry. The downloaded v0.6.0 module has no flex directory. The release's examples/guides/hello uses ui.NewPage with a ui.C declaration function. Page.Config installs immediate-mode painting and input routing. The underlying view is private. ui.Tree is a tree widget.

Ardea shares a gfx.Tree with the page, names dialog identities with Feature and ID, and uses C.Key for content that can move. Box.Draw receives a gfx.Canvas after layout. Graph edges use its reusable PathBuilder and the nodes are native button targets. A release-specific migration table in the guide would prevent mixing these APIs.

## Native build boundary

On darwin/arm64 with Go 1.27.4, disabling CGO excludes internal/filewatch/watch_darwin.go and native platform definitions that import C. Other Darwin files still reference openBackend and nativeApplication. Importing headless/auto does not remove these dependencies. Upstream could document the CGO requirement per target and run a CGO-disabled build matrix for the hello example and app.Driver.

The checkout used for this work lacked a Viva requirement. To reproduce validation without changing the repository module files, run from the repository root in a subshell.

```sh
(
  set -e
  scratch=$(mktemp -d)
  cp go.mod "$scratch/check.mod"
  cp go.sum "$scratch/check.sum"
  export GOFLAGS="-modfile=$scratch/check.mod"
  go mod edit -require=github.com/vivaui/viva@v0.6.0 -require=github.com/ebitengine/purego@v0.11.1
  go mod download github.com/vivaui/viva github.com/ebitengine/purego
  export CGO_ENABLED=1
  go vet ./cmd/ardea-desktop/... ./ui/...
  go test ./ui/... -count=1
  go test ./ui -run '^$' -bench WarmMap -benchmem
  go build -o "$scratch/desktop" ./cmd/ardea-desktop
  go build -tags vivahead -o "$scratch/control" ./cmd/ardea-desktop
  CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -o "$scratch/desktop.exe" ./cmd/ardea-desktop
  CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o "$scratch/desktop-linux" ./cmd/ardea-desktop
  CGO_ENABLED=0 go build -o "$scratch/desktop-nocgo" ./cmd/ardea-desktop
)
```

The last command reproduces the Darwin failure. Cross-compiling checks linking only. Driver tests exercise the painter, input, layout and wake handling without opening a real window. They do not validate Metal presentation, system IME, high-DPI behavior or a live model provider.

## macOS main-thread `LockOSThread` timing

`app.RunCanvas` calls `runtime.LockOSThread()`, which is too late on macOS if the caller performs I/O (e.g., opening SQLite/Bleve stores or probing HTTP endpoints) in `main()` before `RunCanvas`. Once Go's scheduler migrates the `main` goroutine off Thread 0 (`com.apple.main-thread`), `viva_system_reduce_motion` (`dispatch_sync(dispatch_get_main_queue(), ...)`) deadlocks against the parked Thread 0. Calling `runtime.LockOSThread()` in `init()` (or inside `internal/platform/darwin`'s `init()`) prevents the deadlock.
