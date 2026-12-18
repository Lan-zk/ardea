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
	if strings.TrimSpace(root) == "" {
		return func() {}, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		absRoot = root
	}
	absRoot = filepath.Clean(absRoot)

	gate := gateFor(absRoot)
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()

	select {
	case gate <- struct{}{}:
	case <-ctx.Done():
		return nil, fmt.Errorf("acquire library lock %s: %w", absRoot, ctx.Err())
	case <-timer.C:
		return nil, fmt.Errorf("acquire library lock %s: timeout waiting for in-process writer", absRoot)
	}

	releaseGate := func() {
		<-gate
	}

	lockPath := filepath.Join(absRoot, ".ardea.lock")
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		releaseGate()
		return nil, fmt.Errorf("open library lock %s: %w", lockPath, err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for {
		locked, lockErr := tryLockFile(f)
		if locked {
			break
		}
		if lockErr != nil {
			_ = f.Close()
			releaseGate()
			return nil, fmt.Errorf("acquire library lock %s: %w", lockPath, lockErr)
		}
		if err := ctx.Err(); err != nil {
			_ = f.Close()
			releaseGate()
			return nil, fmt.Errorf("acquire library lock %s: %w", lockPath, err)
		}
		if time.Now().After(deadline) {
			_ = f.Close()
			releaseGate()
			return nil, fmt.Errorf("acquire library lock %s: timeout waiting for another process", lockPath)
		}
		select {
		case <-ctx.Done():
			_ = f.Close()
			releaseGate()
			return nil, fmt.Errorf("acquire library lock %s: %w", lockPath, ctx.Err())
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
