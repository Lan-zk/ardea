package plugins

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"

	"github.com/Lan-zk/ardea/internal/library"
)

type Manager struct{ ConfigPath, StoreDir, LockPath string }

func NewDefaultManager() (*Manager, error) {
	path, err := library.DefaultPluginsConfigPath()
	if err != nil {
		return nil, err
	}
	store, err := library.DefaultPluginsStoreDir()
	if err != nil {
		return nil, err
	}
	store, err = filepath.Abs(store)
	if err != nil {
		return nil, err
	}
	lock, err := library.DefaultPluginsLockPath()
	if err != nil {
		return nil, err
	}
	return &Manager{ConfigPath: path, StoreDir: store, LockPath: lock}, nil
}

type InstallPreview struct {
	Manifest   PackageManifest             `json:"manifest"`
	Entry      string                      `json:"entry"`
	Digest     string                      `json:"digest"`
	FileCount  int                         `json:"file_count"`
	TotalBytes int64                       `json:"total_bytes"`
	Existing   *library.MachineParserEntry `json:"existing,omitempty"`
	Conflict   bool                        `json:"conflict"`
	Upgrade    bool                        `json:"upgrade"`
}

type InstallOptions struct {
	AllowReplace   bool
	ExpectedID     string
	ExpectedDigest string
}

type InstallResult struct {
	InstallPreview
	Instance string `json:"instance"`
}

func (p *InstallPreview) compare(cfg library.MachinePluginsConfig) {
	if old, ok := cfg.Parsers[p.Manifest.ID]; ok {
		p.Existing = &old
		p.Conflict = true
		p.Upgrade = old.Source == "managed" && old.Digest != p.Digest
	}
}

func (m *Manager) Inspect(ctx context.Context, pkgPath string) (*InstallPreview, error) {
	p, err := readPackage(ctx, pkgPath, "")
	if err != nil {
		return nil, err
	}
	cfg, err := library.LoadMachinePlugins(m.ConfigPath)
	if err != nil {
		return nil, err
	}
	p.compare(cfg)
	return p, nil
}

func (m *Manager) Install(ctx context.Context, pkgPath string, opts InstallOptions) (*InstallResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := library.BindPluginsStore(m.ConfigPath, m.StoreDir); err != nil {
		return nil, err
	}
	for _, dir := range []string{"staging", "installs", "leases", "runs", "trash", "data"} {
		path := filepath.Join(m.StoreDir, dir)
		if err := os.MkdirAll(path, 0755); err != nil {
			return nil, err
		}
		if st, err := os.Lstat(path); err != nil || !st.IsDir() {
			return nil, fmt.Errorf("unsafe store directory %s", path)
		}
	}
	stage, err := os.MkdirTemp(filepath.Join(m.StoreDir, "staging"), "pkg-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(stage)
	p, err := readPackage(ctx, pkgPath, stage)
	if err != nil {
		return nil, err
	}
	if opts.ExpectedID != "" && p.Manifest.ID != opts.ExpectedID {
		return nil, fmt.Errorf("package plugin ID %q does not match confirmed %q", p.Manifest.ID, opts.ExpectedID)
	}
	if opts.ExpectedDigest != "" && p.Digest != opts.ExpectedDigest {
		return nil, fmt.Errorf("package content changed since preview (digest mismatch)")
	}
	if err := os.Chmod(stage, 0755); err != nil {
		return nil, err
	}
	var uuid [16]byte
	rand.Read(uuid[:])
	uuid[6] = uuid[6]&15 | 64
	uuid[8] = uuid[8]&63 | 128
	result := &InstallResult{InstallPreview: *p, Instance: fmt.Sprintf("inst_%x", uuid)}
	if err := m.publish(ctx, stage, result, opts); err != nil {
		return nil, err
	}
	_ = m.CleanupTrash(ctx)
	return result, nil
}

// Keep the rename and registry commit under M so GC cannot see an unpublished instance.
func (m *Manager) publish(ctx context.Context, stage string, r *InstallResult, opts InstallOptions) error {
	release, err := library.AcquireLockPath(ctx, m.LockPath)
	if err != nil {
		return err
	}
	defer release()
	cfg, err := library.LoadMachinePlugins(m.ConfigPath)
	if err != nil {
		return err
	}
	r.compare(cfg)
	p := r.Manifest
	if r.Conflict && !opts.AllowReplace {
		return fmt.Errorf("parser %q already registered, use --replace", p.ID)
	}
	enabled := true
	e := library.MachineParserEntry{
		Source: "managed", Name: p.Name, Description: p.Description, Version: p.Version,
		Processing: p.Processing, Instance: r.Instance, Digest: r.Digest, Entry: r.Entry,
		Enabled: &enabled, Extensions: p.Extensions, Capabilities: p.Capabilities, TimeoutSec: p.TimeoutSec,
	}
	if r.Existing != nil && r.Existing.Source == "managed" {
		enabled = r.Existing.IsEnabled()
		e.AllowAuto = r.Existing.AllowAuto
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	dst := filepath.Join(m.StoreDir, "installs", r.Instance)
	if err := os.Rename(stage, dst); err != nil {
		return err
	}
	foreign := r.Existing != nil && r.Existing.Source != "managed"
	if r.Upgrade {
		old, err := m.installedManifest(p.ID, *r.Existing)
		if err != nil {
			return errors.Join(err, os.RemoveAll(dst))
		}
		foreign = old.Author != p.Author
	}
	restore := func() error { return nil }
	if foreign {
		// Keep the previous publisher's private data out of reach of the replacement.
		restore, err = m.detachData(p.ID)
		if err != nil {
			return errors.Join(err, os.RemoveAll(dst))
		}
		e.AllowAuto = false
	}
	rollback, err := m.prepareData(r)
	if err != nil {
		return errors.Join(err, restore(), os.RemoveAll(dst))
	}
	if err := m.commitInstall(cfg, p, e, foreign); err != nil {
		return errors.Join(err, rollback(), restore(), os.RemoveAll(dst))
	}
	if foreign || (r.Upgrade && len(p.Settings) == 0) {
		return m.clearSettings(p.ID, true)
	}
	if r.Upgrade {
		return m.retire(p.ID, r.Existing.ConfigRev, release)
	}
	return nil
}

func (m *Manager) detachData(id string) (func() error, error) {
	busy, err := hasLivePluginRuns(m.StoreDir, id)
	if err != nil {
		return nil, err
	}
	if busy {
		return nil, fmt.Errorf("parser %q still running", id)
	}
	path := filepath.Join(m.StoreDir, "data", id)
	st, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return func() error { return nil }, nil
	}
	if err != nil || !st.IsDir() {
		return nil, fmt.Errorf("unsafe plugin data directory")
	}
	detached := filepath.Join(m.StoreDir, "data", ".detached-"+id+"-"+rand.Text())
	if err := os.Rename(path, detached); err != nil {
		return nil, err
	}
	return func() error { return os.Rename(detached, path) }, nil
}

type origin struct {
	ID     string `json:"id"`
	Author string `json:"author"`
	Digest string `json:"digest"`
}

// Without publisher signatures, only an identical package can reclaim detached data.
// Explicit managed upgrades may change digest, but must match the previous registration.
func (m *Manager) prepareData(r *InstallResult) (func() error, error) {
	id := r.Manifest.ID
	dir := filepath.Join(m.StoreDir, "data", id)
	marker := filepath.Join(dir, ".origin.json")
	want := origin{id, r.Manifest.Author, r.Digest}
	var previous []byte
	st, err := os.Lstat(dir)
	created := os.IsNotExist(err)
	if created {
		if err := os.Mkdir(dir, 0700); err != nil {
			return nil, err
		}
	} else {
		if err != nil {
			return nil, err
		}
		if !st.IsDir() {
			return nil, fmt.Errorf("unsafe data directory for %s", id)
		}
		info, err := os.Lstat(marker)
		if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
			return nil, fmt.Errorf("unknown data origin for %s", id)
		}
		previous, err = os.ReadFile(marker)
		if err != nil {
			return nil, err
		}
		var old origin
		expected := want
		if r.Existing != nil && r.Existing.Source == "managed" {
			expected.Digest = r.Existing.Digest
		}
		if json.Unmarshal(previous, &old) != nil || old != expected {
			return nil, fmt.Errorf("data origin mismatch for %s", id)
		}
		if old == want {
			return func() error { return nil }, nil
		}
	}
	data, err := json.Marshal(want)
	if err == nil {
		err = replaceMarker(marker, data)
	}
	if err != nil {
		if created {
			_ = os.Remove(dir)
		}
		return nil, err
	}
	return func() error {
		if created {
			return os.RemoveAll(dir)
		}
		return replaceMarker(marker, previous)
	}, nil
}

func replaceMarker(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".origin-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func (m *Manager) Uninstall(ctx context.Context, id string, purgeData bool) error {
	if err := validateID(id); err != nil {
		return err
	}
	release, err := library.AcquireLockPath(ctx, m.LockPath)
	if err != nil {
		return err
	}
	defer release()
	cfg, err := library.LoadMachinePlugins(m.ConfigPath)
	if err != nil {
		return err
	}
	if cfg.Parsers[id].Source != "managed" {
		return fmt.Errorf("parser %q is not managed", id)
	}
	var data *os.Root
	if purgeData {
		// Pin the directory so cleanup cannot follow a replaced parent outside the store.
		base := filepath.Join(m.StoreDir, "data")
		if st, statErr := os.Lstat(base); statErr == nil {
			if !st.IsDir() {
				return fmt.Errorf("unsafe plugin data directory")
			}
			data, err = os.OpenRoot(base)
			if err != nil {
				return err
			}
			defer data.Close()
		} else if !os.IsNotExist(statErr) {
			return statErr
		}
		busy, err := hasLivePluginRuns(m.StoreDir, id)
		if err != nil {
			return err
		}
		if busy {
			return fmt.Errorf("parser %q still running", id)
		}
	}
	if err := library.BindPluginsStore(m.ConfigPath, m.StoreDir); err != nil {
		return err
	}
	delete(cfg.Parsers, id)
	library.RevokeAutoGrantsForPlugin(&cfg, id)
	if err := library.SaveMachinePlugins(m.ConfigPath, cfg); err != nil {
		return err
	}
	if err := m.clearSettings(id, purgeData); err != nil {
		return fmt.Errorf("uninstalled but failed to clear settings: %w", err)
	}
	// Rename before releasing M so a concurrent reinstall cannot lose its new data.
	var removed string
	if data != nil {
		removed = ".purge-" + rand.Text()
		err = data.Rename(id, removed)
		if os.IsNotExist(err) {
			err = nil
			removed = ""
		}
	}
	release()
	if err == nil && removed != "" {
		err = data.RemoveAll(removed)
	}
	if err != nil {
		err = fmt.Errorf("uninstalled %s but failed to purge its data: %w", id, err)
	}
	_ = m.CleanupTrash(ctx)
	return err
}

type ExecSession struct {
	Command, DataDir, Instance string
	RuntimeSettingsJSON        []byte   `json:"-"`
	SecretValues               []string `json:"-"`
	HasSecrets                 bool
	ConfigRev                  int
	ConfigTrustDigest          string
	close                      func() error
	markStarted                func(pid int) error
}

// MarkStarted records the launched child PID in the run record, clearing the
// pre-launch pending state.
func (s *ExecSession) MarkStarted(pid int) error {
	if s == nil || s.markStarted == nil {
		return nil
	}
	return s.markStarted(pid)
}

func (s *ExecSession) Close() error { return s.close() }

func (m *Manager) BeginExecution(ctx context.Context, id string, authorize ...func(library.MachineParserEntry, *EvaluatedSettings) error) (*ExecSession, error) {
	if err := validateID(id); err != nil {
		return nil, err
	}
	release, err := library.AcquireLockPath(ctx, m.LockPath)
	if err != nil {
		return nil, err
	}
	defer release()
	cfg, err := library.LoadMachinePlugins(m.ConfigPath)
	if err != nil {
		return nil, err
	}
	e, ok := cfg.Parsers[id]
	if !ok {
		return nil, fmt.Errorf("parser %q not registered", id)
	}
	if !e.IsEnabled() {
		return nil, fmt.Errorf("parser %q disabled", id)
	}
	if err := library.BindPluginsStore(m.ConfigPath, m.StoreDir); err != nil {
		return nil, err
	}
	state, err := m.readState(id, e)
	if err != nil {
		return nil, fmt.Errorf("parser %q configuration invalid", id)
	}
	ev := EvaluateSettings(state.manifest, state.values, state.secrets, e.Digest)
	if ev.ConfigStatus == "incomplete" || ev.ConfigStatus == "invalid" {
		return nil, fmt.Errorf("parser %q configuration %s", id, ev.ConfigStatus)
	}
	if e.ConfigStatus == "incomplete" || e.ConfigStatus == "invalid" || ev.ConfigTrustDigest != e.ConfigTrustDigest {
		return nil, fmt.Errorf("parser %q configuration invalid or changed", id)
	}
	if e.EffectiveProcessing != "" && e.EffectiveProcessing != ev.EffectiveProcessing || !slices.Equal(e.ActiveEndpoints, ev.ActiveEndpoints) {
		return nil, fmt.Errorf("parser %q endpoint or processing metadata changed", id)
	}
	if len(authorize) > 1 || (state.manifest.ManifestVersion == 2 && (len(authorize) == 0 || authorize[0] == nil)) {
		return nil, fmt.Errorf("parser %q requires execution authorization", id)
	}
	if len(authorize) == 1 && authorize[0] != nil {
		ev.Registry = &cfg
		if err := authorize[0](e, ev); err != nil {
			return nil, err
		}
	}
	session := &ExecSession{
		Command: e.Command, DataDir: filepath.Join(m.StoreDir, "data", id), Instance: e.Instance,
		RuntimeSettingsJSON: ev.RuntimeSettingsJSON, SecretValues: ev.SecretValues, HasSecrets: len(ev.SecretValues) > 0,
		ConfigRev: e.ConfigRev, ConfigTrustDigest: ev.ConfigTrustDigest,
	}
	if e.Source != "managed" {
		session.close = func() error { return nil }
		return session, nil
	}
	if validatePackagePath(e.Entry) != nil {
		return nil, fmt.Errorf("invalid parser entry")
	}
	store, err := filepath.Abs(m.StoreDir)
	if err != nil {
		return nil, err
	}
	unlock, err := AcquireSharedLease(ctx, store, e.Instance)
	if err != nil {
		return nil, err
	}
	cmd := filepath.Join(store, "installs", e.Instance, filepath.FromSlash(e.Entry))
	st, err := os.Lstat(cmd)
	if err != nil || !st.Mode().IsRegular() {
		unlock()
		return nil, fmt.Errorf("missing or invalid parser entry %s", cmd)
	}
	run, err := writeRun(store, e.Instance, id)
	if err != nil {
		unlock()
		return nil, err
	}
	session.Command = cmd
	session.markStarted = func(pid int) error { return markRunStarted(run, e.Instance, pid) }
	session.close = sync.OnceValue(func() error {
		defer unlock()
		return os.Remove(run)
	})
	return session, nil
}

func windowsBusy(err error) bool {
	// Windows reports access denied or a sharing/lock violation for open executables.
	return runtime.GOOS == "windows" && (errors.Is(err, os.ErrPermission) || errors.Is(err, syscall.Errno(32)) || errors.Is(err, syscall.Errno(33)))
}

// CleanupTrash only detaches instances while holding M. Recursive deletion can be slow.
func (m *Manager) CleanupTrash(ctx context.Context) error {
	pending, err := m.detach(ctx)
	if err != nil {
		return err
	}
	var failures []error
	for _, name := range pending {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := os.RemoveAll(filepath.Join(m.StoreDir, "trash", name)); err != nil {
			if !windowsBusy(err) {
				failures = append(failures, err)
			}
			continue
		}
		if err := os.Remove(filepath.Join(m.StoreDir, "leases", name+".lock")); err != nil && !os.IsNotExist(err) {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

func (m *Manager) detach(ctx context.Context) ([]string, error) {
	release, err := library.AcquireLockPath(ctx, m.LockPath)
	if err != nil {
		return nil, err
	}
	defer release()
	st, err := os.Stat(m.ConfigPath)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := library.BindPluginsStore(m.ConfigPath, m.StoreDir); err != nil {
		return nil, err
	}
	if st.Size() == 0 {
		return nil, fmt.Errorf("empty plugin registry")
	}
	cfg, err := library.LoadMachinePlugins(m.ConfigPath)
	if err != nil {
		return nil, err
	}
	// LoadMachinePlugins treats a missing file as an empty registry. Never collect
	// against that default if the file disappeared or was replaced during the read.
	after, err := os.Stat(m.ConfigPath)
	if err != nil || !os.SameFile(st, after) || after.Size() != st.Size() {
		return nil, fmt.Errorf("plugin registry changed during GC")
	}
	active := map[string]bool{}
	for _, e := range cfg.Parsers {
		if e.Source == "managed" {
			active[strings.ToLower(e.Instance)] = true
		}
	}
	var pending []string
	for _, dir := range []string{"trash", "installs"} {
		path := filepath.Join(m.StoreDir, dir)
		info, err := os.Lstat(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("unsafe store directory %s", path)
		}
		entries, err := os.ReadDir(path)
		if err != nil {
			return nil, err
		}
		for _, item := range entries {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			name := item.Name()
			if !item.IsDir() || active[strings.ToLower(name)] || validatePackagePath(name) != nil {
				continue
			}
			unlock, err := TryAcquireExclusiveLease(m.StoreDir, name)
			if errors.Is(err, ErrLeaseBusy) {
				continue
			}
			if err != nil {
				return nil, err
			}
			live, err := hasLiveRuns(m.StoreDir, name)
			if err == nil && !live && dir == "installs" {
				trash := filepath.Join(m.StoreDir, "trash")
				if err = os.MkdirAll(trash, 0755); err == nil {
					err = os.Rename(filepath.Join(path, name), filepath.Join(trash, name))
					if windowsBusy(err) {
						// Windows may keep an executable open after its owner exits.
						unlock()
						continue
					}
				}
			}
			unlock()
			if err != nil {
				return nil, err
			}
			if !live {
				pending = append(pending, name)
			}
		}
	}
	return pending, nil
}
