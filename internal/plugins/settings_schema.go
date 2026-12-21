package plugins

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Lan-zk/ardea/internal/library"
)

type SettingSpec struct {
	Key         string            `toml:"key" json:"key"`
	Type        string            `toml:"type" json:"type"`
	Label       string            `toml:"label" json:"label"`
	Description string            `toml:"description" json:"description,omitempty"`
	Placeholder string            `toml:"placeholder" json:"placeholder,omitempty"`
	Group       string            `toml:"group" json:"group,omitempty"`
	Default     any               `toml:"default" json:"default,omitempty"`
	Required    bool              `toml:"required" json:"required,omitempty"`
	Min         *float64          `toml:"min" json:"min,omitempty"`
	Max         *float64          `toml:"max" json:"max,omitempty"`
	Options     []SettingOption   `toml:"options" json:"options,omitempty"`
	PathKind    string            `toml:"path_kind" json:"path_kind,omitempty"`
	Readonly    bool              `toml:"readonly" json:"readonly,omitempty"`
	ShowWhen    *SettingCondition `toml:"show_when" json:"show_when,omitempty"`
}

type SettingOption struct {
	Value       string `toml:"value" json:"value"`
	Label       string `toml:"label" json:"label"`
	Description string `toml:"description" json:"description,omitempty"`
	Processing  string `toml:"processing" json:"processing,omitempty"`
}

type SettingCondition struct {
	Key    string   `toml:"key" json:"key"`
	Values []string `toml:"values" json:"values"`
}

type SecretRecord struct {
	Value                 string `json:"value"`
	ArtifactDigest        string `json:"artifact_digest"`
	CredentialScopeDigest string `json:"credential_scope_digest"`
}

type EvaluatedSettings struct {
	EffectiveProcessing   string                        `json:"effective_processing"`
	ConfigTrustDigest     string                        `json:"config_trust_digest"`
	CredentialScopeDigest string                        `json:"credential_scope_digest"`
	ConfigStatus          string                        `json:"config_status"`
	ActiveEndpoints       []string                      `json:"active_endpoints"`
	SecretValues          []string                      `json:"-"`
	RuntimeSettingsJSON   []byte                        `json:"-"`
	Visible               map[string]bool               `json:"visible"`
	Detached              map[string]bool               `json:"detached"`
	Errors                map[string]string             `json:"errors"`
	Values                map[string]any                `json:"values"`
	Registry              *library.MachinePluginsConfig `json:"-"`
}

var settingKey = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

const maxSafeInteger = 9007199254740991

func (s SettingSpec) option(value any) (SettingOption, bool) {
	for _, o := range s.Options {
		if o.Value == value {
			return o, true
		}
	}
	return SettingOption{}, false
}

func validateSettings(m PackageManifest) error {
	if m.ManifestVersion == 1 && m.Settings != nil {
		return errors.New("settings require manifest_version=2")
	}
	if len(m.Settings) > 64 {
		return errors.New("too many settings")
	}
	seen := map[string]SettingSpec{}
	selector := ""
	for _, s := range m.Settings {
		if !settingKey.MatchString(s.Key) || seen[s.Key].Key != "" {
			return errors.New("invalid or duplicate setting key")
		}
		if err := s.validate(seen); err != nil {
			return fmt.Errorf("setting %s: %w", s.Key, err)
		}
		if len(s.Options) > 0 && s.Options[0].Processing != "" {
			if selector != "" || s.ShowWhen != nil || !s.Required || s.Default == nil {
				return errors.New("expected a single unconditional required processing selector with default")
			}
			selector = s.Key
		}
		seen[s.Key] = s
	}
	// With a fixed processing mode even the default must obey its endpoint policy.
	if selector == "" {
		for _, s := range m.Settings {
			if s.Type == "url" && s.Default != nil {
				if _, _, err := NormalizeSettingURL(s.Default.(string), m.Processing); err != nil {
					return fmt.Errorf("setting %s: %w", s.Key, err)
				}
			}
		}
	}
	return nil
}

func (s SettingSpec) validate(seen map[string]SettingSpec) error {
	if strings.TrimSpace(s.Label) == "" || utf8.RuneCountInString(s.Label) > 120 || len(s.Description) > 4096 || len(s.Group) > 512 || len(s.Placeholder) > 1024 {
		return errors.New("missing label or excessive text length")
	}
	switch s.Type {
	case "string", "url", "select", "bool", "int", "number", "path":
	case "secret":
		if s.Default != nil {
			return errors.New("secret defaults are forbidden")
		}
	default:
		return errors.New("invalid type")
	}
	if (s.PathKind != "" && s.Type != "path") || (s.Type == "path" && s.PathKind != "file" && s.PathKind != "dir") {
		return errors.New("invalid path_kind")
	}
	if s.Readonly && (s.Type != "url" || s.Default == nil) {
		return errors.New("readonly requires a URL default")
	}
	for _, bound := range []*float64{s.Min, s.Max} {
		if bound != nil && ((s.Type != "int" && s.Type != "number") || !validNumber(*bound, s.Type)) {
			return errors.New("invalid numeric bound")
		}
	}
	if s.Min != nil && s.Max != nil && *s.Min > *s.Max {
		return errors.New("min exceeds max")
	}
	if (s.Options != nil && s.Type != "select") || (s.Type == "select" && (len(s.Options) == 0 || len(s.Options) > 64)) {
		return errors.New("only select accepts options and requires 1 to 64")
	}
	unique := map[string]bool{}
	for _, o := range s.Options {
		if strings.TrimSpace(o.Value) == "" || unique[o.Value] || len(o.Value) > 512 || strings.TrimSpace(o.Label) == "" || utf8.RuneCountInString(o.Label) > 120 || len(o.Description) > 4096 {
			return errors.New("invalid or duplicate option")
		}
		unique[o.Value] = true
		if (o.Processing == "") != (s.Options[0].Processing == "") || !slices.Contains([]string{"", "local", "local_service", "remote_service"}, o.Processing) {
			return errors.New("invalid or missing option processing")
		}
	}
	if c := s.ShowWhen; c != nil {
		parent := seen[c.Key]
		if (parent.Type != "select" && parent.Type != "bool") || len(c.Values) == 0 || len(c.Values) > 64 {
			return errors.New("show_when requires a preceding select or bool and values")
		}
		for _, v := range c.Values {
			if _, ok := parent.option(v); !ok && !(parent.Type == "bool" && (v == "true" || v == "false")) {
				return errors.New("invalid show_when value")
			}
		}
	}
	if s.Default != nil {
		// An endpoint may only be visible under a different processing mode.
		if _, err := s.checked(s.Default, "local", false); err != nil {
			return fmt.Errorf("invalid default: %w", err)
		}
	}
	return nil
}

func NormalizeSettingURL(raw string, effectiveProcessing string) (string, bool, error) {
	invalid := errors.New("invalid endpoint URL")
	if raw == "" || strings.ContainsAny(raw, "?#\\") || strings.IndexFunc(raw, unicode.IsControl) >= 0 || strings.IndexFunc(raw, unicode.IsSpace) >= 0 {
		return "", false, invalid
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Hostname() == "" || strings.HasSuffix(u.Host, ":") || (u.Scheme != "https" && u.Scheme != "http") {
		return "", false, invalid
	}
	host := strings.ToLower(u.Hostname())
	ip, ipErr := netip.ParseAddr(host)
	if strings.Contains(host, "%") || (ipErr != nil && strings.ContainsAny(host, "[]:")) || strings.HasPrefix(u.Host, "[") != ip.Is6() {
		return "", false, invalid
	}
	loopback := strings.TrimSuffix(host, ".") == "localhost" || ip.Unmap().IsLoopback()
	https := u.Scheme == "https"
	switch effectiveProcessing {
	case "local_service":
		if host != "localhost" && host != "127.0.0.1" && host != "::1" {
			return "", false, errors.New("local_service requires a loopback URL")
		}
	case "remote_service":
		if !https && loopback {
			return "", false, errors.New("remote_service forbids loopback HTTP")
		}
	case "local":
	default:
		return "", false, errors.New("invalid processing mode")
	}
	p := u.Port()
	u.Host = host
	if ip.Is6() {
		u.Host = "[" + host + "]"
	}
	if p != "" {
		n, err := strconv.ParseUint(p, 10, 16)
		if err != nil || n == 0 {
			return "", false, invalid
		}
		if !(https && n == 443 || !https && n == 80) {
			u.Host = net.JoinHostPort(host, strconv.Itoa(int(n)))
		}
	}
	// Use the original suffix to preserve escape casing and encoded slashes,
	// including when the path also contains literal Unicode.
	_, authority, _ := strings.Cut(raw, "://")
	name, _, _ := strings.Cut(authority, "/")
	path := authority[len(name):]
	return u.Scheme + "://" + u.Host + path, https, nil
}

func validNumber(n float64, kind string) bool {
	return !math.IsNaN(n) && !math.IsInf(n, 0) && (kind != "int" || math.Trunc(n) == n && math.Abs(n) <= maxSafeInteger)
}

func (s SettingSpec) checked(v any, processing string, runtime bool) (any, error) {
	bad := errors.New("invalid setting value")
	switch s.Type {
	case "bool":
		if b, ok := v.(bool); ok {
			return b, nil
		}
	case "number", "int":
		var n float64
		switch x := v.(type) {
		case int:
			n = float64(x)
		case int64:
			n = float64(x)
		case float64:
			n = x
		case json.Number:
			f, err := x.Float64()
			if err != nil {
				return nil, bad
			}
			n = f
		default:
			return nil, bad
		}
		if !validNumber(n, s.Type) || s.Min != nil && n < *s.Min || s.Max != nil && n > *s.Max {
			return nil, errors.New("number outside allowed range")
		}
		if s.Type == "int" {
			return int64(n), nil
		}
		return n, nil
	default:
		str, ok := v.(string)
		if !ok || len(str) > 16384 || !utf8.ValidString(str) {
			return nil, bad
		}
		switch s.Type {
		case "select":
			if _, ok := s.option(str); !ok {
				return nil, bad
			}
		case "url":
			normalized, _, err := NormalizeSettingURL(str, processing)
			return normalized, err
		case "path":
			if str == "" || strings.ContainsRune(str, 0) {
				return nil, bad
			}
			if runtime {
				info, err := os.Stat(str)
				if err != nil || s.PathKind == "file" && !info.Mode().IsRegular() || s.PathKind == "dir" && !info.IsDir() {
					return nil, errors.New("path missing or wrong kind")
				}
			}
		case "string", "secret":
		default:
			return nil, bad
		}
		return str, nil
	}
	return nil, bad
}

func settingsDigest(fields map[string]any) string {
	// The payloads below contain only strings, string slices and a version number.
	b, _ := json.Marshal(fields)
	return fmt.Sprintf("sha256:%x", sha256.Sum256(b))
}

func (e *EvaluatedSettings) missing(key string) {
	if e.ConfigStatus != "invalid" {
		e.ConfigStatus = "incomplete"
	}
	e.Errors[key] = "required value missing"
}

func (e *EvaluatedSettings) invalid(key, msg string) {
	e.ConfigStatus = "invalid"
	e.Errors[key] = msg
}

func EvaluateSettings(m PackageManifest, values map[string]any, secrets map[string]SecretRecord, pluginDigest string) *EvaluatedSettings {
	e := &EvaluatedSettings{
		EffectiveProcessing: m.Processing, ConfigStatus: "ready", ActiveEndpoints: []string{},
		Visible: map[string]bool{}, Detached: map[string]bool{}, Errors: map[string]string{}, Values: map[string]any{},
	}
	if e.EffectiveProcessing == "" {
		e.EffectiveProcessing = "local"
	}
	// The unconditional selector can appear after an endpoint in declaration order.
	key, mode := "", ""
	specs := map[string]SettingSpec{}
	for _, s := range m.Settings {
		specs[s.Key] = s
		if len(s.Options) > 0 && s.Options[0].Processing != "" {
			value, ok := values[s.Key]
			if !ok {
				value = s.Default
			}
			if o, ok := s.option(value); ok {
				key, mode = s.Key, o.Value
				e.EffectiveProcessing = o.Processing
			}
		}
	}
	for k := range values {
		if spec, ok := specs[k]; !ok || spec.Type == "secret" {
			e.invalid(k, "unexpected value")
		}
	}
	for k := range secrets {
		if specs[k].Type != "secret" {
			e.invalid(k, "unexpected credential")
		}
	}
	for _, s := range m.Settings {
		if c := s.ShowWhen; c != nil {
			parent, ok := e.Values[c.Key]
			if !ok || !e.Visible[c.Key] || !slices.Contains(c.Values, fmt.Sprint(parent)) {
				continue
			}
		}
		e.Visible[s.Key] = true
		if s.Type == "secret" {
			continue
		}
		v, ok := values[s.Key]
		if !ok {
			v = s.Default
		} else if s.Readonly && v != s.Default {
			e.invalid(s.Key, "readonly URL cannot be changed")
			continue
		}
		if (v == nil && !ok) || (v == "" && s.Required) {
			if s.Required {
				e.missing(s.Key)
			}
			continue
		}
		val, err := s.checked(v, e.EffectiveProcessing, true)
		if err != nil {
			e.invalid(s.Key, err.Error())
			continue
		}
		e.Values[s.Key] = val
		if s.Type == "url" {
			e.ActiveEndpoints = append(e.ActiveEndpoints, val.(string))
		}
	}
	if e.EffectiveProcessing == "remote_service" && len(e.ActiveEndpoints) == 0 {
		e.missing("url")
	}
	e.ConfigTrustDigest = settingsDigest(map[string]any{
		"version": 1, "effective_processing": e.EffectiveProcessing,
		"processing_selector_key": key, "processing_selector_value": mode,
		"active_endpoints": e.ActiveEndpoints,
	})
	e.CredentialScopeDigest = settingsDigest(map[string]any{
		"plugin_id": m.ID, "plugin_digest": pluginDigest,
		"effective_processing": e.EffectiveProcessing, "active_endpoints": e.ActiveEndpoints,
	})
	if len(m.Settings) == 0 {
		// Only pre-settings manifests can match a legacy digest-less grant.
		if m.ManifestVersion != 2 {
			e.ConfigTrustDigest = ""
		}
		if e.ConfigStatus == "ready" {
			e.ConfigStatus = "not_applicable"
		}
		return e
	}
	// Only add credentials once every visible endpoint has been checked.
	runtime := make(map[string]any, len(m.Settings))
	for k, v := range e.Values {
		runtime[k] = v
	}
	for _, s := range m.Settings {
		if s.Type != "secret" {
			continue
		}
		rec, ok := secrets[s.Key]
		if ok && (rec.Value == "" || rec.ArtifactDigest != pluginDigest || rec.CredentialScopeDigest != e.CredentialScopeDigest) {
			e.Detached[s.Key] = true
		}
		if !e.Visible[s.Key] {
			continue
		}
		if !ok || rec.Value == "" || e.Detached[s.Key] {
			if s.Required {
				e.missing(s.Key)
			}
			continue
		}
		if _, err := s.checked(rec.Value, e.EffectiveProcessing, true); err != nil {
			e.invalid(s.Key, err.Error())
			continue
		}
		runtime[s.Key] = rec.Value
		e.SecretValues = append(e.SecretValues, rec.Value)
	}
	e.RuntimeSettingsJSON, _ = json.Marshal(map[string]any{"version": 1, "values": runtime})
	return e
}
