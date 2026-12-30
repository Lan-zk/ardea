package parser

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/plugins"
)

type FileBatchPlugin struct {
	id string
	library.MachineParserEntry
	DataDir             string                                                  `json:"-"`
	RuntimeSettingsJSON []byte                                                  `json:"-"`
	SecretValues        []string                                                `json:"-"`
	HasSecrets          bool                                                    `json:"-"`
	BeginExec           func(context.Context, *FileBatchPlugin) (func(), error) `json:"-"`
	BeforeExec          func(ctx context.Context) (release func(), err error)   `json:"-"`
	MarkStarted         func(pid int) error                                    `json:"-"`
}

func NewFileBatchPlugin(id string, entry library.MachineParserEntry) *FileBatchPlugin {
	return &FileBatchPlugin{id: id, MachineParserEntry: entry}
}
func (p *FileBatchPlugin) Name() string { return p.id }
func (p *FileBatchPlugin) Supports(ext string) bool {
	for _, e := range p.Extensions {
		if strings.EqualFold(strings.TrimPrefix(e, "."), strings.TrimPrefix(ext, ".")) {
			return true
		}
	}
	return false
}

// A nil result indicates data directory setup failed. Never pass it to
// exec.Cmd, which would inherit the entire parent environment.
func pluginEnv(pass []string, dataDir string) []string {
	allowedKeys := make(map[string]struct{}, len(pass))
	for _, k := range pass {
		allowedKeys[strings.ToUpper(strings.TrimSpace(k))] = struct{}{}
	}
	env := []string{}
	for _, v := range os.Environ() {
		k, _, _ := strings.Cut(v, "=")
		upper := strings.ToUpper(k)
		_, allowed := allowedKeys[upper]
		switch upper {
		case "ARDEA_PLUGIN_DATA_DIR", "ARDEA_PLUGIN_SETTINGS_FILE":
			continue
		case "PATH", "HOME", "TMPDIR", "TEMP", "TMP", "USERPROFILE", "LANG", "SYSTEMROOT", "WINDIR":
			allowed = true
		}
		if allowed || strings.HasPrefix(upper, "LC_") {
			env = append(env, v)
		}
	}
	if dataDir != "" {
		abs, err := filepath.Abs(dataDir)
		if err != nil || os.MkdirAll(abs, 0o700) != nil {
			return nil
		}
		env = append(env, "ARDEA_PLUGIN_DATA_DIR="+abs)
	}
	return env
}

// Drain even oversized lines so a noisy child cannot block on a full pipe.
func readLogs(r io.Reader, progress func(int, string)) string {
	br := bufio.NewReaderSize(r, 8192)
	var tail [16]string
	n := 0
	var last time.Time
	for {
		line, more, err := br.ReadLine()
		if err != nil {
			break
		}
		if more {
			for more && err == nil {
				_, more, err = br.ReadLine()
			}
			continue
		}
		s := string(line)
		tail[n%len(tail)] = s
		n++
		if raw, ok := strings.CutPrefix(s, "ARDEA_PROGRESS "); ok && progress != nil && time.Since(last) >= 100*time.Millisecond {
			var event struct {
				Percent *int
				Message string
			}
			if json.Unmarshal([]byte(raw), &event) == nil && event.Percent != nil && *event.Percent >= 0 && *event.Percent <= 100 {
				progress(*event.Percent, event.Message)
				last = time.Now()
			}
		}
	}
	var logs strings.Builder
	for i := max(0, n-len(tail)); i < n; i++ {
		logs.WriteString(tail[i%len(tail)])
		logs.WriteByte('\n')
	}
	return strings.TrimSpace(logs.String())
}

func runPlugin(ctx context.Context, cmd *exec.Cmd, progress func(int, string), markStarted func(pid int) error) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	r, w, err := os.Pipe()
	if err != nil {
		return "", err
	}
	defer r.Close()
	cmd.Stdout = w
	cmd.Stderr = w
	tree, err := startTree(cmd)
	w.Close()
	if err != nil {
		return "", err
	}
	if markStarted != nil && cmd.Process != nil {
		if err := markStarted(cmd.Process.Pid); err != nil {
			tree.kill()
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			<-done
			return "", fmt.Errorf("record plugin start: %w", err)
		}
	}
	logs := make(chan string, 1)
	go func() { logs <- readLogs(r, progress) }()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err = <-done:
		tree.kill()
	case <-ctx.Done():
		tree.terminate()
		time.Sleep(300 * time.Millisecond)
		tree.kill()
		<-done
		err = ctx.Err()
	}
	// An escaped descendant may still hold a copy of the pipe.
	timer := time.AfterFunc(time.Second, func() { r.Close() })
	defer timer.Stop()
	return <-logs, err
}

func (p *FileBatchPlugin) Parse(parent context.Context, o ParseOptions) (*model.CanonicalDocument, error) {
	if err := library.ValidateParserID(p.id); err != nil {
		return nil, err
	}
	if err := parent.Err(); err != nil {
		return nil, err
	}
	if !p.IsEnabled() {
		return nil, fmt.Errorf("parser %s is disabled", p.id)
	}
	if p.BeginExec != nil {
		// A shared parser must not retain or race another job's credentials.
		job := *p
		p = &job
		release, err := p.BeginExec(parent, p)
		if err != nil {
			return nil, err
		}
		if release != nil {
			defer release()
		}
	} else if p.BeforeExec != nil {
		release, err := p.BeforeExec(parent)
		if err != nil {
			return nil, err
		}
		if release != nil {
			defer release()
		}
	}

	dir, err := os.MkdirTemp("", "ardea-parser-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	dir, err = filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if p.RuntimeSettingsJSON != nil {
		if err := plugins.SecureJobDir(dir); err != nil {
			return nil, err
		}
	}
	sha, input, book, err := library.PreparePrivateSource(o.SourcePath, dir)
	if err != nil {
		return nil, err
	}
	if o.BookID == "" {
		o.BookID = book
	}
	if o.SHA256 == "" {
		o.SHA256 = sha
	}
	o.ParserHint = p.id
	request := filepath.Join(dir, "request.json")
	data, err := json.Marshal(map[string]any{"protocol_version": 1, "source_path": filepath.Base(input), "output_path": "result.json", "format": strings.ToLower(strings.TrimPrefix(filepath.Ext(input), "."))})
	if err != nil {
		return nil, err
	}
	if err = os.WriteFile(request, data, 0600); err != nil {
		return nil, err
	}
	timeout := time.Duration(p.TimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	cmd := exec.Command(p.Command, append(slices.Clone(p.Args), "--request", request)...)
	cmd.Dir = dir
	cmd.Env = pluginEnv(p.EnvPass, p.DataDir)
	if cmd.Env == nil {
		return nil, fmt.Errorf("parser %s cannot prepare data directory %q", p.id, p.DataDir)
	}
	if p.RuntimeSettingsJSON != nil {
		path := filepath.Join(dir, "settings.json")
		if err := os.WriteFile(path, p.RuntimeSettingsJSON, 0600); err != nil {
			return nil, err
		}
		cmd.Env = append(cmd.Env, "ARDEA_PLUGIN_SETTINGS_FILE="+path)
	}
	sensitive := p.HasSecrets || len(p.SecretValues) > 0
	progress := o.ProgressFn
	if sensitive && progress != nil {
		progress = func(percent int, _ string) { o.ProgressFn(percent, "Parsing document") }
	}
	logs, err := runPlugin(ctx, cmd, progress, p.MarkStarted)
	if sensitive {
		logs = ""
	}
	if parent.Err() != nil {
		return nil, fmt.Errorf("parser %s canceled: %w", p.id, parent.Err())
	}
	if ctx.Err() != nil {
		return nil, fmt.Errorf("parser %s timeout: %w: %s", p.id, ctx.Err(), logs)
	}
	if err != nil {
		return nil, fmt.Errorf("parser %s failed: %w: %s", p.id, err, logs)
	}
	d, err := readResult(filepath.Join(dir, "result.json"), o, p.SecretValues)
	if err != nil {
		if sensitive {
			// Decoder and validation errors may quote arbitrary child output.
			return nil, fmt.Errorf("parser %s invalid output", p.id)
		}
		return nil, fmt.Errorf("parser %s invalid output: %w: %s", p.id, err, logs)
	}
	return d, parent.Err()
}

func readResult(path string, o ParseOptions, secrets []string) (*model.CanonicalDocument, error) {
	const limit = 256 << 20
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return nil, fmt.Errorf("expected regular result.json <= 256 MiB")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	current, err := f.Stat()
	if err != nil || !os.SameFile(info, current) {
		return nil, fmt.Errorf("result.json changed")
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if len(data) > limit || !utf8.Valid(data) {
		return nil, fmt.Errorf("invalid size or UTF-8")
	}
	var ext ExtractedDocument
	if err = json.Unmarshal(data, &ext); err != nil {
		return nil, err
	}
	if len(secrets) > 0 {
		redactExtracted(&ext, secrets)
	}
	return AssembleCanonicalDocument(&ext, o)
}

// Redact decoded strings before deriving document IDs, warnings or quality reports.
// Matching raw JSON would miss credentials represented with escape sequences.
func redactExtracted(d *ExtractedDocument, secrets []string) {
	secrets = slices.Clone(secrets)
	slices.SortFunc(secrets, func(a, b string) int { return len(b) - len(a) })
	var pairs []string
	for _, s := range secrets {
		if s != "" {
			pairs = append(pairs, s, "[REDACTED]")
		}
	}
	replace := strings.NewReplacer(pairs...).Replace
	redact := func(values []string) {
		for i, v := range values {
			values[i] = replace(v)
		}
	}
	d.ParserVersion = replace(d.ParserVersion)
	d.Metadata.Title = replace(d.Metadata.Title)
	d.Metadata.Author = replace(d.Metadata.Author)
	d.Metadata.Language = replace(d.Metadata.Language)
	d.Metadata.Genre = replace(d.Metadata.Genre)
	redact(d.Warnings)
	for i := range d.Blocks {
		b := &d.Blocks[i]
		b.RawText = replace(b.RawText)
		b.PageLabel = replace(b.PageLabel)
		redact(b.FootnoteRefs)
		if b.SectionHint != nil {
			redact(b.SectionHint.HeadingPath)
		}
	}
	for i := range d.Footnotes {
		n := &d.Footnotes[i]
		n.Key = replace(n.Key)
		n.Label = replace(n.Label)
		n.RawText = replace(n.RawText)
		n.PageLabel = replace(n.PageLabel)
	}
}
