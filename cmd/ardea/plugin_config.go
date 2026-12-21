package main

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Lan-zk/ardea/internal/plugins"
	"github.com/spf13/cobra"
)

func newPluginConfigCmd(opts *cliOptions) *cobra.Command {
	var stdin bool
	cmd := &cobra.Command{
		Use:   "config <id> [set <key> <value> | set <key> --secret-stdin | unset <key>]",
		Short: "Inspect or update machine-local parser settings",
		Args:  cobra.RangeArgs(1, 4),
		RunE: func(cmd *cobra.Command, args []string) error {
			mgr, err := plugins.NewDefaultManager()
			if err != nil {
				return err
			}
			id := args[0]
			view, err := mgr.GetSettingsView(cmd.Context(), id)
			if err != nil {
				return err
			}
			if len(args) > 1 || stdin {
				input, err := pluginSettingEdit(view, args[1:], stdin, cmd.InOrStdin())
				if err != nil {
					return err
				}
				view, err = mgr.SaveSettings(cmd.Context(), id, input)
				if err != nil {
					return err
				}
			}
			return printPluginSettings(cmd.OutOrStdout(), opts.jsonOutput, id, view)
		},
	}
	cmd.Flags().BoolVar(&stdin, "secret-stdin", false, "Read a secret from stdin, removing one trailing newline")
	// Never echo an accidental flag-like credential as part of a parsing error.
	cmd.SetFlagErrorFunc(func(*cobra.Command, error) error {
		return fmt.Errorf("invalid config flag, use --secret-stdin for secrets")
	})
	return cmd
}

func pluginSettingEdit(view *plugins.SettingsView, args []string, stdin bool, in io.Reader) (plugins.SaveSettingsInput, error) {
	out := plugins.SaveSettingsInput{ExpectedConfigRev: view.ConfigRev}
	if len(args) < 2 {
		return out, fmt.Errorf("expected set <key> <value>, set <key> --secret-stdin or unset <key>")
	}
	key := args[1]
	var kind string
	for _, spec := range view.Settings {
		if spec.Key == key {
			kind = spec.Type
			break
		}
	}
	if kind == "" {
		return out, fmt.Errorf("unknown setting")
	}
	if args[0] == "unset" && len(args) == 2 && !stdin {
		out.UnsetKeys = []string{key}
		return out, nil
	}
	if args[0] != "set" {
		return out, fmt.Errorf("expected set or unset")
	}
	if kind == "secret" {
		if !stdin || len(args) != 2 {
			return out, fmt.Errorf("use set %s --secret-stdin without a command-line value", key)
		}
		const limit = 1 << 20
		b, err := io.ReadAll(io.LimitReader(in, limit+1))
		if err != nil || len(b) > limit || !utf8.Valid(b) {
			return out, fmt.Errorf("cannot read a valid secret from stdin")
		}
		value := strings.TrimSuffix(string(b), "\r\n")
		if len(value) == len(b) {
			value = strings.TrimSuffix(value, "\n")
		}
		if value == "" {
			return out, fmt.Errorf("empty secret, use unset to remove it")
		}
		out.Secrets = map[string]string{key: value}
		return out, nil
	}
	if stdin || len(args) != 3 {
		return out, fmt.Errorf("expected set %s <value>", key)
	}
	raw := args[2]
	var value any = raw
	switch kind {
	case "bool":
		if raw != "true" && raw != "false" {
			return out, fmt.Errorf("expected true or false")
		}
		value = raw == "true"
	case "int":
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return out, fmt.Errorf("expected integer")
		}
		value = n
	case "number":
		n, err := strconv.ParseFloat(raw, 64)
		if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
			return out, fmt.Errorf("expected finite number")
		}
		value = n
	}
	out.Values = map[string]any{key: value}
	return out, nil
}

func printPluginSettings(w io.Writer, asJSON bool, id string, v *plugins.SettingsView) error {
	type field struct {
		Key     string `json:"key"`
		Type    string `json:"type"`
		Visible bool   `json:"visible"`
		Status  string `json:"status"`
		Error   string `json:"error,omitempty"`
	}
	fields := make([]field, 0, len(v.Settings))
	for _, s := range v.Settings {
		f := field{Key: s.Key, Type: s.Type, Visible: v.Visible[s.Key], Status: "unset", Error: v.Errors[s.Key]}
		if s.Type == "secret" {
			f.Status = v.SecretStatus[s.Key]
		} else if _, ok := v.Values[s.Key]; ok {
			f.Status = "set"
		}
		fields = append(fields, f)
	}
	var warnings []string
	for _, url := range v.ActiveEndpoints {
		if strings.HasPrefix(url, "http://") {
			warnings = append(warnings, "HTTP endpoint uses unencrypted transport")
			break
		}
	}
	if asJSON {
		return json.NewEncoder(w).Encode(map[string]any{"id": id, "config_rev": v.ConfigRev, "config_status": v.ConfigStatus, "effective_processing": v.EffectiveProcessing, "active_endpoints": v.ActiveEndpoints, "fields": fields, "warnings": warnings, "errors": v.Errors})
	}
	fmt.Fprintf(w, "%s\tconfig=%s rev=%d processing=%s endpoints=%q\n", id, v.ConfigStatus, v.ConfigRev, v.EffectiveProcessing, v.ActiveEndpoints)
	for _, warning := range warnings {
		fmt.Fprintln(w, "warning:", warning)
	}
	for _, f := range fields {
		fmt.Fprintf(w, "%s\t%s visible=%t status=%s\n", f.Key, f.Type, f.Visible, f.Status)
	}
	for key, msg := range v.Errors {
		fmt.Fprintf(w, "%s\t%s\n", key, msg)
	}
	return nil
}
