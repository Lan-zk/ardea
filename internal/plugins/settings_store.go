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
	"strconv"

	"github.com/Lan-zk/ardea/internal/library"
)

type SaveSettingsInput struct {
	ExpectedConfigRev int
	Values            map[string]any
	Secrets           map[string]string `json:"-"`
	UnsetKeys         []string
}

type SettingsView struct {
	EvaluatedSettings
	Digest       string            `json:"digest"`
	ConfigRev    int               `json:"config_rev"`
	Settings     []SettingSpec     `json:"settings"`
	SecretStatus map[string]string `json:"secret_status"`
}

type settingsState struct {
	manifest PackageManifest
	values   map[string]any
	secrets  map[string]SecretRecord
}

func (s settingsState) view(e library.MachineParserEntry, ev *EvaluatedSettings) *SettingsView {
	v := &SettingsView{EvaluatedSettings: *ev, Digest: library.EffectiveDigest(e), ConfigRev: e.ConfigRev, Settings: s.manifest.Settings, SecretStatus: map[string]string{}}
	v.RuntimeSettingsJSON = nil
	v.SecretValues = nil
	v.Registry = nil
	for _, spec := range s.manifest.Settings {
		if spec.Type != "secret" {
			continue
		}
		status := "unset"
		if rec, ok := s.secrets[spec.Key]; ok {
			status = "set"
			if rec.ArtifactDigest != e.Digest || rec.CredentialScopeDigest != ev.CredentialScopeDigest || rec.Value == "" {
				status = "detached"
			}
		}
		v.SecretStatus[spec.Key] = status
	}
	return v
}

func SecureJobDir(path string) error { return checkPrivate(path, true, true) }

func (m *Manager) privateDir(kind, id string, create bool) (string, error) {
	if err := validateID(id); err != nil {
		return "", err
	}
	path := m.StoreDir
	if err := checkStoreRoot(path); err != nil {
		return "", err
	}
	for _, part := range []string{kind, id} {
		path = filepath.Join(path, part)
		created := false
		if create {
			err := os.Mkdir(path, 0700)
			if err != nil && !os.IsExist(err) {
				return "", err
			}
			created = err == nil
		}
		if err := checkPrivate(path, true, created); err != nil {
			return "", err
		}
	}
	return path, nil
}

func (m *Manager) readRevision(kind, id string, rev int, dst any) error {
	dir, err := m.privateDir(kind, id, false)
	if err != nil {
		return err
	}
	path := filepath.Join(dir, strconv.Itoa(rev)+".json")
	if err := checkPrivate(path, false, false); err != nil {
		return err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, dst)
}

func (m *Manager) writeRevision(kind, id string, rev int, value any) error {
	dir, err := m.privateDir(kind, id, true)
	if err != nil {
		return err
	}
	data, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("invalid plugin settings")
	}
	f, err := os.CreateTemp(dir, ".rev-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = checkPrivate(f.Name(), false, true); err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	target := filepath.Join(dir, strconv.Itoa(rev)+".json")
	if err := checkPrivate(target, false, false); err != nil && !os.IsNotExist(err) {
		return err
	}
	return os.Rename(f.Name(), target)
}

func (m *Manager) readState(id string, e library.MachineParserEntry) (settingsState, error) {
	s := settingsState{values: map[string]any{}, secrets: map[string]SecretRecord{}}
	if e.Source != "managed" {
		s.manifest = PackageManifest{ID: id, Processing: e.Processing, ManifestVersion: 1}
		return s, nil
	}
	p, err := m.installedManifest(id, e)
	if err != nil {
		return s, err
	}
	s.manifest = p
	if e.ConfigRev > 0 {
		if m.readRevision("config", id, e.ConfigRev, &s.values) != nil || m.readRevision("secrets", id, e.ConfigRev, &s.secrets) != nil || s.values == nil || s.secrets == nil {
			return s, fmt.Errorf("invalid plugin settings")
		}
		for _, spec := range p.Settings {
			if _, ok := s.values[spec.Key]; ok && spec.Type == "secret" {
				return s, fmt.Errorf("invalid plugin settings")
			}
		}
	}
	return s, nil
}

func (m *Manager) GetSettingsView(ctx context.Context, id string) (*SettingsView, error) {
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
	s, err := m.readState(id, e)
	if err != nil {
		s.secrets = nil
		return s.view(e, &EvaluatedSettings{ConfigStatus: "invalid", Errors: map[string]string{"": "invalid plugin configuration"}}), nil
	}
	ev := EvaluateSettings(s.manifest, s.values, s.secrets, e.Digest)
	if ev.ConfigTrustDigest != e.ConfigTrustDigest {
		ev.invalid("", "configuration does not match registry")
	}
	return s.view(e, ev), nil
}

func applyEvaluation(e *library.MachineParserEntry, p PackageManifest, ev *EvaluatedSettings) {
	e.HasSettings = len(p.Settings) > 0
	e.ConfigStatus = ev.ConfigStatus
	e.EffectiveProcessing = ev.EffectiveProcessing
	e.ActiveEndpoints = ev.ActiveEndpoints
	e.ConfigTrustDigest = ev.ConfigTrustDigest
}

func (s settingsState) update(in SaveSettingsInput, digest string) (*EvaluatedSettings, error) {
	specs := map[string]SettingSpec{}
	for _, spec := range s.manifest.Settings {
		specs[spec.Key] = spec
	}
	for _, key := range in.UnsetKeys {
		if _, ok := specs[key]; !ok {
			return nil, fmt.Errorf("unknown setting %q", key)
		}
		delete(s.values, key)
		delete(s.secrets, key)
	}
	for key, val := range in.Values {
		spec, ok := specs[key]
		if !ok || spec.Type == "secret" || spec.Readonly {
			return nil, fmt.Errorf("setting %q is not writable as a value", key)
		}
		s.values[key] = val
	}
	ev := EvaluateSettings(s.manifest, s.values, s.secrets, digest)
	// A scope change must not reactivate old credentials on a later return to the original endpoint.
	for key := range ev.Detached {
		rec := s.secrets[key]
		rec.Value = ""
		s.secrets[key] = rec
	}
	for key, val := range in.Secrets {
		if _, err := specs[key].checked(val, ev.EffectiveProcessing, true); err != nil || specs[key].Type != "secret" || val == "" || !ev.Visible[key] {
			return nil, fmt.Errorf("invalid or inactive secret setting %q", key)
		}
		s.secrets[key] = SecretRecord{Value: val, ArtifactDigest: digest, CredentialScopeDigest: ev.CredentialScopeDigest}
	}
	return EvaluateSettings(s.manifest, s.values, s.secrets, digest), nil
}

func (m *Manager) persist(s settingsState, e *library.MachineParserEntry, ev *EvaluatedSettings) error {
	id := s.manifest.ID
	e.ConfigRev++
	applyEvaluation(e, s.manifest, ev)
	if err := m.writeRevision("config", id, e.ConfigRev, s.values); err != nil {
		return err
	}
	if err := m.writeRevision("secrets", id, e.ConfigRev, s.secrets); err != nil {
		return errors.Join(err, m.removeRevision("config", id, e.ConfigRev))
	}
	return nil
}

func (m *Manager) removeRevision(kind, id string, rev int) error {
	if rev == 0 {
		return nil
	}
	dir, err := m.privateDir(kind, id, false)
	if err != nil {
		return err
	}
	return os.Remove(filepath.Join(dir, strconv.Itoa(rev)+".json"))
}

func (m *Manager) SaveSettings(ctx context.Context, id string, in SaveSettingsInput) (*SettingsView, error) {
	release, err := library.AcquireLockPath(ctx, m.LockPath)
	if err != nil {
		return nil, err
	}
	defer release()
	if err := library.BindPluginsStore(m.ConfigPath, m.StoreDir); err != nil {
		return nil, err
	}
	cfg, err := library.LoadMachinePlugins(m.ConfigPath)
	if err != nil {
		return nil, err
	}
	e, ok := cfg.Parsers[id]
	if !ok || e.Source != "managed" {
		return nil, fmt.Errorf("managed parser required")
	}
	if e.ConfigRev != in.ExpectedConfigRev {
		return nil, fmt.Errorf("plugin config revision conflict")
	}
	s, err := m.readState(id, e)
	if err != nil {
		return nil, err
	}
	if len(s.manifest.Settings) == 0 {
		return nil, fmt.Errorf("parser has no settings")
	}
	ev, err := s.update(in, e.Digest)
	if err != nil {
		return nil, err
	}
	if e.ConfigTrustDigest != ev.ConfigTrustDigest || ev.ConfigStatus != "ready" {
		library.RevokeAutoGrantsForPlugin(&cfg, id)
	}
	if err = m.persist(s, &e, ev); err != nil {
		return nil, err
	}
	cfg.SchemaVersion = 2
	cfg.Parsers[id] = e
	if err = library.SaveMachinePlugins(m.ConfigPath, cfg); err != nil {
		return nil, errors.Join(err, m.removeRevision("secrets", id, e.ConfigRev), m.removeRevision("config", id, e.ConfigRev))
	}
	v := s.view(e, ev)
	return v, m.retire(id, in.ExpectedConfigRev, release)
}

// Detach old names under M so cleanup after unlock cannot erase a reinstall.
func (m *Manager) retire(id string, rev int, release func()) error {
	var files []string
	var failures []error
	if rev > 0 {
		for _, kind := range []string{"secrets", "config"} {
			dir, err := m.privateDir(kind, id, false)
			if err == nil {
				target := filepath.Join(dir, ".retired-"+rand.Text())
				err = os.Rename(filepath.Join(dir, strconv.Itoa(rev)+".json"), target)
				if err == nil {
					files = append(files, target)
				}
			}
			failures = append(failures, err)
		}
	}
	release()
	for _, file := range files {
		if err := os.Remove(file); !os.IsNotExist(err) {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

func (m *Manager) clearSettings(id string, purge bool) error {
	kinds := []string{"secrets"}
	if purge {
		kinds = append(kinds, "config")
	}
	for _, kind := range kinds {
		dir, err := m.privateDir(kind, id, false)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if err = os.RemoveAll(dir); err != nil {
			return err
		}
	}
	return nil
}

func (m *Manager) RegisterManualPlugin(ctx context.Context, id string, e library.MachineParserEntry) error {
	if e.Source != "" && e.Source != "manual" {
		return fmt.Errorf("expected manual parser")
	}
	e.Source = "manual"
	e.ConfigRev, e.HasSettings, e.ActiveEndpoints = 0, false, nil
	e.ConfigStatus, e.ConfigTrustDigest, e.EffectiveProcessing = "", "", ""
	return m.changeRegistration(ctx, id, &e)
}

func (m *Manager) RemovePlugin(ctx context.Context, id string) error {
	return m.changeRegistration(ctx, id, nil)
}

func (m *Manager) changeRegistration(ctx context.Context, id string, next *library.MachineParserEntry) error {
	if err := library.ValidateParserID(id); err != nil {
		return err
	}
	release, err := library.AcquireLockPath(ctx, m.LockPath)
	if err != nil {
		return err
	}
	defer release()
	if err := library.BindPluginsStore(m.ConfigPath, m.StoreDir); err != nil {
		return err
	}
	cfg, err := library.LoadMachinePlugins(m.ConfigPath)
	if err != nil {
		return err
	}
	old, ok := cfg.Parsers[id]
	if next == nil {
		if !ok {
			return fmt.Errorf("parser %q not registered", id)
		}
		delete(cfg.Parsers, id)
	} else {
		cfg.Parsers[id] = *next
	}
	if next == nil || old.Source == "managed" || library.EffectiveDigest(old) != library.EffectiveDigest(*next) {
		library.RevokeAutoGrantsForPlugin(&cfg, id)
	}
	if err = library.SaveMachinePlugins(m.ConfigPath, cfg); err != nil {
		return err
	}
	if old.Source == "managed" || next == nil {
		return m.clearSettings(id, true)
	}
	return nil
}

// prepareData has verified the previous publisher and artifact before migration.
func (m *Manager) commitInstall(cfg library.MachinePluginsConfig, p PackageManifest, e library.MachineParserEntry, foreign bool) error {
	old := cfg.Parsers[p.ID]
	if foreign {
		old = library.MachineParserEntry{}
	}
	same := old.Source == "managed" && old.Digest == e.Digest
	s := settingsState{manifest: p, values: map[string]any{}, secrets: map[string]SecretRecord{}}
	if old.Source == "managed" && old.ConfigRev > 0 {
		prev, err := m.readState(p.ID, old)
		if err != nil {
			return err
		}
		e.ConfigRev = old.ConfigRev
		if same {
			s = prev
		} else {
			types := map[string]string{}
			for _, spec := range prev.manifest.Settings {
				types[spec.Key] = spec.Type
			}
			for _, spec := range p.Settings {
				if types[spec.Key] != spec.Type {
					continue
				}
				if spec.Type == "secret" {
					if rec, ok := prev.secrets[spec.Key]; ok {
						// Retain only a detached marker, never transfer plaintext to another artifact.
						rec.Value = ""
						s.secrets[spec.Key] = rec
					}
				} else if val, ok := prev.values[spec.Key]; ok && !spec.Readonly {
					s.values[spec.Key] = val
				}
			}
		}
	}
	ev := EvaluateSettings(p, s.values, s.secrets, e.Digest)
	applyEvaluation(&e, p, ev)
	if !same || old.ConfigTrustDigest != e.ConfigTrustDigest || ev.ConfigStatus == "invalid" || ev.ConfigStatus == "incomplete" {
		library.RevokeAutoGrantsForPlugin(&cfg, p.ID)
	}
	migrated := !same && old.ConfigRev > 0 && len(p.Settings) > 0
	if migrated {
		if err := m.persist(s, &e, ev); err != nil {
			return err
		}
	} else if !same {
		e.ConfigRev = 0
	}
	cfg.SchemaVersion = 2
	cfg.Parsers[p.ID] = e
	if err := library.SaveMachinePlugins(m.ConfigPath, cfg); err != nil {
		if migrated {
			return errors.Join(err, m.removeRevision("secrets", p.ID, e.ConfigRev), m.removeRevision("config", p.ID, e.ConfigRev))
		}
		return err
	}
	return nil
}

func (m *Manager) installedManifest(id string, e library.MachineParserEntry) (PackageManifest, error) {
	path := filepath.Join(m.StoreDir, "installs", e.Instance, "plugin.toml")
	for _, dir := range []string{m.StoreDir, filepath.Dir(filepath.Dir(path)), filepath.Dir(path)} {
		if st, err := os.Lstat(dir); err != nil || !st.IsDir() {
			return PackageManifest{}, fmt.Errorf("unsafe install directory")
		}
	}
	if st, err := os.Lstat(path); err != nil || !st.Mode().IsRegular() {
		return PackageManifest{}, fmt.Errorf("invalid installed manifest")
	}
	f, err := os.Open(path)
	if err != nil {
		return PackageManifest{}, err
	}
	defer f.Close()
	p, err := DecodeManifest(f)
	if err != nil || p.ID != id {
		return PackageManifest{}, fmt.Errorf("invalid installed manifest")
	}
	target, err := MatchTarget(p, runtime.GOOS, runtime.GOARCH)
	if err != nil || target.Entry != e.Entry {
		return PackageManifest{}, fmt.Errorf("installed parser entry mismatch")
	}
	return p, nil
}
