package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

var ErrLeaseBusy = errors.New("plugin instance lease busy")

func AcquireSharedLease(ctx context.Context, storeDir, instance string) (func(), error) {
	return acquireLease(ctx, storeDir, instance, false)
}

func TryAcquireExclusiveLease(storeDir, instance string) (func(), error) {
	return acquireLease(context.Background(), storeDir, instance, true)
}

func acquireLease(ctx context.Context, storeDir, instance string, exclusive bool) (func(), error) {
	if validatePackagePath(instance) != nil || strings.Contains(instance, "/") {
		return nil, fmt.Errorf("invalid instance %q", instance)
	}
	dir := filepath.Join(storeDir, "leases")
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, instance+".lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	// Closing the descriptor releases its OS lock. Never unlink an active lock file.
	release := sync.OnceFunc(func() { _ = f.Close() })
	for {
		if err := ctx.Err(); err != nil {
			release()
			return nil, err
		}
		err = tryFileLease(f, exclusive)
		if err == nil {
			return release, nil
		}
		if exclusive || !errors.Is(err, ErrLeaseBusy) {
			release()
			return nil, err
		}
		select {
		case <-ctx.Done():
			release()
			return nil, ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
	}
}

type RunRecord struct {
	Instance  string    `json:"instance"`
	PluginID  string    `json:"plugin_id"`
	PID       int       `json:"pid"`
	StartedAt time.Time `json:"started_at"`
	BootID    string    `json:"boot_id,omitempty"`
	Pending   bool      `json:"pending,omitempty"`
}

func writeRun(storeDir, instance, id string) (string, error) {
	dir := filepath.Join(storeDir, "runs")
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, instance+"_*.json")
	if err != nil {
		return "", err
	}
	// Before launch only the host PID is known. Its exit cannot prove a child exited.
	record := RunRecord{Instance: instance, PluginID: id, PID: os.Getpid(), StartedAt: time.Now().UTC(), BootID: bootID(), Pending: true}
	err = json.NewEncoder(f).Encode(record)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		_ = os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

// pendingRunTTL bounds how long a pre-launch run record with only the host PID
// can block exclusive operations (uninstall/GC). The normal path rewrites the
// record with the child PID as soon as cmd.Start succeeds.
const pendingRunTTL = 2 * time.Minute

// markRunStarted atomically promotes a pending run record to the launched child
// PID so host crashes can no longer pin the record via the host process.
func markRunStarted(path, instance string, pid int) error {
	if path == "" {
		return errors.New("mark run started: empty record path")
	}
	if pid <= 0 || pid > 1<<31-1 {
		return fmt.Errorf("mark run started: invalid pid %d", pid)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var r RunRecord
	if err := json.Unmarshal(data, &r); err != nil {
		return fmt.Errorf("mark run started: %w", err)
	}
	if r.Instance != instance {
		return fmt.Errorf("mark run started: record instance %q does not match %q", r.Instance, instance)
	}
	r.PID = pid
	r.Pending = false
	r.StartedAt = time.Now().UTC()
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, "."+instance+"_*.tmp")
	if err != nil {
		return err
	}
	err = json.NewEncoder(f).Encode(r)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		_ = os.Remove(f.Name())
		return err
	}
	if err := os.Rename(f.Name(), path); err != nil {
		_ = os.Remove(f.Name())
		return err
	}
	return nil
}

func hasLiveRuns(storeDir, instance string) (bool, error) {
	return checkRuns(storeDir, instance, "")
}

func hasLivePluginRuns(storeDir, id string) (bool, error) {
	return checkRuns(storeDir, "", id)
}

// The caller holds M, preventing concurrent run creation. Close may still remove records.
func checkRuns(storeDir, instance, id string) (bool, error) {
	dir := filepath.Join(storeDir, "runs")
	files, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return true, err
	}
	for _, file := range files {
		name := file.Name()
		if !strings.HasSuffix(name, ".json") || (instance != "" && !strings.HasPrefix(name, instance+"_")) {
			continue
		}
		path := filepath.Join(dir, name)
		info, err := file.Info()
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return true, err
		}
		if !info.Mode().IsRegular() || info.Size() > 64<<10 {
			return true, nil
		}
		data, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return true, err
		}
		var r RunRecord
		if json.Unmarshal(data, &r) != nil || r.Instance == "" || !strings.HasPrefix(name, r.Instance+"_") || r.PluginID == "" || r.StartedAt.IsZero() || r.PID <= 0 || r.PID > 1<<31-1 {
			return true, nil
		}
		if id != "" && r.PluginID != id {
			continue
		}
		if instance != "" && r.Instance != instance {
			return true, nil
		}
		current := bootID()
		rebooted := current != "" && r.BootID != "" && current != r.BootID
		if r.Pending {
			// Pre-launch record (host PID only): alive only while the host is
			// alive and the short launch window has not elapsed.
			if !rebooted && !processGone(r.PID) && time.Since(r.StartedAt) < pendingRunTTL {
				return true, nil
			}
		} else if !rebooted && !processGone(r.PID) {
			return true, nil
		}
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return true, err
		}
	}
	return false, nil
}
