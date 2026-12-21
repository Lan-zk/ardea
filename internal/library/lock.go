package library

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

var (
	inProcLockMu sync.Mutex
	inProcGates  = map[string]chan struct{}{}
)

func gateFor(absRoot string) chan struct{} {
	inProcLockMu.Lock()
	defer inProcLockMu.Unlock()
	ch, ok := inProcGates[absRoot]
	if !ok {
		ch = make(chan struct{}, 1)
		inProcGates[absRoot] = ch
	}
	return ch
}

// AcquireLock acquires an exclusive in-process and cross-process OS lock on the library root.
// The lock file (.ardea.lock) is never unlinked on release, avoiding flock unlink races and
// ensuring OS-level automatic release on process crash.
func AcquireLock(ctx context.Context, root string) (func(), error) {
	return acquireLock(ctx, root, 5*time.Second, true)
}

// AcquireLockWait shares one timeout across both waits. Nonpositive timeouts
// leave cancellation and deadlines entirely to ctx.
func AcquireLockWait(ctx context.Context, root string, timeout time.Duration) (func(), error) {
	return acquireLock(ctx, root, timeout, false)
}

func acquireLock(ctx context.Context, root string, timeout time.Duration, perStage bool) (func(), error) {
	if strings.TrimSpace(root) == "" {
		return func() {}, nil
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		absRoot = root
	}
	absRoot = filepath.Clean(absRoot)
	return acquireLockPath(ctx, absRoot, filepath.Join(absRoot, ".ardea.lock"), timeout, perStage)
}

// AcquireLockPath acquires an exclusive in-process and cross-process OS lock on
// an arbitrary lock file path, creating parent directories as needed.
func AcquireLockPath(ctx context.Context, path string) (func(), error) {
	if strings.TrimSpace(path) == "" {
		return func() {}, nil
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		absPath = path
	}
	absPath = filepath.Clean(absPath)
	if err := os.MkdirAll(filepath.Dir(absPath), 0o755); err != nil {
		return nil, fmt.Errorf("create lock dir %s: %w", filepath.Dir(absPath), err)
	}
	return acquireLockPath(ctx, absPath, absPath, 5*time.Second, true)
}

func acquireLockPath(ctx context.Context, gateKey, lockPath string, timeout time.Duration, perStage bool) (func(), error) {
	if ctx == nil {
		ctx = context.Background()
	}

	gate := gateFor(gateKey)
	var timer *time.Timer
	var expired <-chan time.Time
	if timeout > 0 {
		timer = time.NewTimer(timeout)
		defer timer.Stop()
		expired = timer.C
	}

	select {
	case gate <- struct{}{}:
	case <-ctx.Done():
		return nil, fmt.Errorf("acquire library lock %s: %w", gateKey, ctx.Err())
	case <-expired:
		return nil, fmt.Errorf("acquire library lock %s: timeout waiting for in-process writer", gateKey)
	}

	releaseGate := func() {
		<-gate
	}

	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		releaseGate()
		return nil, fmt.Errorf("open library lock %s: %w", lockPath, err)
	}

	// Legacy AcquireLock grants a fresh five seconds for the file lock.
	if perStage {
		timer.Reset(timeout)
	}
	fail := func(err error) (func(), error) {
		_ = f.Close()
		releaseGate()
		return nil, fmt.Errorf("acquire library lock %s: %w", lockPath, err)
	}
	for {
		select {
		case <-ctx.Done():
			return fail(ctx.Err())
		case <-expired:
			return fail(fmt.Errorf("timeout waiting for another process"))
		default:
		}
		locked, lockErr := tryLockFile(f)
		if locked {
			break
		}
		if lockErr != nil {
			return fail(lockErr)
		}
		select {
		case <-ctx.Done():
			return fail(ctx.Err())
		case <-expired:
			return fail(fmt.Errorf("timeout waiting for another process"))
		case <-time.After(25 * time.Millisecond):
		}
	}

	_ = f.Truncate(0)
	_, _ = f.Seek(0, 0)
	_, _ = fmt.Fprintf(f, "pid=%d\n", os.Getpid())

	var once sync.Once
	return func() {
		once.Do(func() {
			_ = unlockFile(f)
			_ = f.Close()
			releaseGate()
		})
	}, nil
}
