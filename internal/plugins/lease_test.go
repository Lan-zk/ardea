package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestSharedLeaseAcrossProcesses(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ARDEA_PLUGINS_CONFIG", filepath.Join(dir, "plugins.toml"))
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if childDir := os.Getenv("ARDEA_TEST_LEASE_CHILD"); childDir != "" {
		release, err := AcquireSharedLease(ctx, childDir, "inst_test")
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		if _, err = os.Stdout.Write([]byte("L")); err != nil {
			t.Fatal(err)
		}
		if _, err = io.Copy(io.Discard, os.Stdin); err != nil {
			t.Fatal(err)
		}
		return
	}
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestSharedLeaseAcrossProcesses$")
	cmd.Env = append(os.Environ(), "ARDEA_TEST_LEASE_CHILD="+dir)
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var ready [1]byte
	if _, err = io.ReadFull(out, ready[:]); err != nil || ready[0] != 'L' {
		t.Fatalf("child lease: %q, %v", ready, err)
	}
	unlock, err := AcquireSharedLease(ctx, dir, "inst_test")
	if err != nil {
		t.Fatal(err)
	}
	unlock()
	unlock()
	if _, err = TryAcquireExclusiveLease(dir, "inst_test"); !errors.Is(err, ErrLeaseBusy) {
		t.Fatalf("child lease lost: %v", err)
	}
	mgr := Manager{ConfigPath: os.Getenv("ARDEA_PLUGINS_CONFIG"), StoreDir: dir, LockPath: filepath.Join(dir, "plugins.lock")}
	if err = os.WriteFile(mgr.ConfigPath, []byte("[parsers]\n"), 0600); err != nil {
		t.Fatal(err)
	}
	orphan := filepath.Join(dir, "installs", "inst_test")
	if err = os.MkdirAll(orphan, 0755); err != nil {
		t.Fatal(err)
	}
	if err = mgr.CleanupTrash(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(orphan); err != nil {
		t.Fatalf("GC removed leased instance: %v", err)
	}
	if err = in.Close(); err != nil {
		t.Fatal(err)
	}
	if err = cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	if err = mgr.CleanupTrash(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(orphan); !os.IsNotExist(err) {
		t.Fatalf("GC failed to remove unused instance: %v", err)
	}
	exclusive, err := TryAcquireExclusiveLease(dir, "inst_test")
	if err != nil {
		t.Fatal(err)
	}
	defer exclusive()
	wait, stop := context.WithTimeout(ctx, 50*time.Millisecond)
	defer stop()
	if _, err = AcquireSharedLease(wait, dir, "inst_test"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	if _, err = TryAcquireExclusiveLease(dir, "../escape"); err == nil {
		t.Fatal("accepted traversal")
	}
}

func TestRunRecords(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ARDEA_PLUGINS_CONFIG", filepath.Join(dir, "plugins.toml"))
	path, err := writeRun(dir, "inst_test", "demo")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var r RunRecord
	if err = json.Unmarshal(raw, &r); err != nil || r.PID != os.Getpid() || r.StartedAt.IsZero() || r.Instance != "inst_test" || r.PluginID != "demo" || !r.Pending {
		t.Fatalf("run %s: %v", raw, err)
	}
	if live, err := hasLivePluginRuns(dir, "demo"); !live || err != nil {
		t.Fatal(live, err)
	}
	if live, err := hasLivePluginRuns(dir, "other"); live || err != nil {
		t.Fatal(live, err)
	}
	check := func(data []byte, want bool) {
		t.Helper()
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		if live, err := hasLiveRuns(dir, "inst_test"); live != want || err != nil {
			t.Fatal(live, err)
		}
	}
	check([]byte("{"), true)
	// A pending record whose host PID is gone is stale (host exited before launch).
	r.PID = 1<<31 - 1
	data, _ := json.Marshal(r)
	check(data, false)
	r.Pending = false
	data, _ = json.Marshal(r)
	check(data, false)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if bootID() != "" {
		r.PID = os.Getpid()
		r.BootID = "previous-boot"
		data, _ = json.Marshal(r)
		check(data, false)
	}
}

func TestMarkRunStarted(t *testing.T) {
	dir := t.TempDir()
	path, err := writeRun(dir, "inst_start", "demo")
	if err != nil {
		t.Fatal(err)
	}
	if err := markRunStarted(path, "inst_start", 424242); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var r RunRecord
	if err := json.Unmarshal(raw, &r); err != nil || r.PID != 424242 || r.Pending {
		t.Fatalf("mark started record %s: %v", raw, err)
	}
	if err := markRunStarted(path, "other_instance", 424242); err == nil {
		t.Fatal("mark started accepted mismatched instance")
	}
	// A pending record older than the launch window no longer pins the instance.
	pendingPath, err := writeRun(dir, "inst_old", "demo")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(pendingPath)
	var old RunRecord
	if err := json.Unmarshal(raw, &old); err != nil {
		t.Fatal(err)
	}
	old.StartedAt = time.Now().UTC().Add(-pendingRunTTL - time.Second)
	raw, _ = json.Marshal(old)
	if err := os.WriteFile(pendingPath, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if live, err := hasLiveRuns(dir, "inst_old"); live || err != nil {
		t.Fatal(live, err)
	}
}
