package library

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestAcquireLockWaitGate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		root := t.TempDir()
		release, err := AcquireLock(nil, root)
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		start := time.Now()
		if _, err := AcquireLock(nil, root); err == nil || time.Since(start) != 5*time.Second {
			t.Fatalf("legacy gate timeout: %v after %v", err, time.Since(start))
		}
		if _, err := AcquireLockWait(nil, root, 20*time.Millisecond); err == nil || !strings.Contains(err.Error(), "in-process") {
			t.Fatalf("gate timeout: %v", err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		time.AfterFunc(20*time.Millisecond, cancel)
		if _, err := AcquireLockWait(ctx, root, 0); !errors.Is(err, context.Canceled) {
			t.Fatalf("gate cancellation: %v", err)
		}
		time.AfterFunc(6*time.Second, release)
		unlock, err := AcquireLockWait(context.Background(), root, -1)
		if err != nil {
			t.Fatal(err)
		}
		unlock()
	})
}

func TestAcquireLockWaitSharedTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		root := t.TempDir()
		// Hold the OS lock independently of the in-process gate.
		f, err := os.OpenFile(filepath.Join(root, ".ardea.lock"), os.O_CREATE|os.O_RDWR, 0600)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if ok, err := tryLockFile(f); !ok || err != nil {
			t.Fatalf("hold file lock: %v", err)
		}
		gate := gateFor(root)
		gate <- struct{}{}
		start := time.Now()
		time.AfterFunc(150*time.Millisecond, func() { <-gate })
		if _, err := AcquireLockWait(context.Background(), root, 300*time.Millisecond); err == nil || !strings.Contains(err.Error(), "another process") {
			t.Fatalf("file timeout: %v", err)
		}
		if elapsed := time.Since(start); elapsed != 300*time.Millisecond {
			t.Fatalf("expected shared 300ms timeout, got %v", elapsed)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
		defer cancel()
		if _, err := AcquireLockWait(ctx, root, -1); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("file cancellation: %v", err)
		}
		if err := unlockFile(f); err != nil {
			t.Fatal(err)
		}
		release, err := AcquireLockWait(context.Background(), root, time.Second)
		if err != nil {
			t.Fatal(err)
		}
		release()
	})
}
