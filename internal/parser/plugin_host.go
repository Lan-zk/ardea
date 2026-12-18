package parser

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/Lan-zk/ardea/internal/anchor"
	"github.com/Lan-zk/ardea/internal/model"
)

type StdioPlugin struct {
	PluginName string
	model.PluginEntry
}

func NewStdioPlugin(name string, cfg model.PluginEntry) *StdioPlugin { return &StdioPlugin{name, cfg} }
func (p StdioPlugin) Name() string                                   { return p.PluginName }
func (p StdioPlugin) Supports(ext string) bool {
	for _, e := range p.Extensions {
		if strings.EqualFold(ext, e) {
			return true
		}
	}
	return false
}

type progressWriter func(int, string)

func (w progressWriter) Write(data []byte) (int, error) {
	if w != nil {
		for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			if line != "" {
				w(0, line)
			}
		}
	}
	return len(data), nil
}

func (p StdioPlugin) Parse(parent context.Context, o ParseOptions) (*model.CanonicalDocument, error) {
	timeout := time.Duration(p.TimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, p.Command, p.Args...)
	cmd.WaitDelay = 500 * time.Millisecond
	cmd.Stderr = progressWriter(o.ProgressFn)
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, w := io.Pipe()
	cmd.Stdout = w
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	// Wait concurrently so inherited output descriptors cannot defeat the deadline.
	done := make(chan struct{})
	go func() { w.CloseWithError(cmd.Wait()); close(done) }()
	defer func() {
		in.Close()
		out.Close()
		select {
		case <-done:
		case <-time.After(100 * time.Millisecond):
			cancel()
			<-done
		}
	}()
	const maxPluginOutputBytes = int64(256 << 20)
	enc, dec := json.NewEncoder(in), json.NewDecoder(io.LimitReader(out, maxPluginOutputBytes))
	call := func(id int, method string, params any) (json.RawMessage, error) {
		if err := enc.Encode(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}); err != nil {
			return nil, err
		}
		for {
			var msg struct {
				JSONRPC string
				ID      *int
				Method  string
				Result  json.RawMessage
				Error   *struct {
					Code    int
					Message string
				}
			}
			if err := dec.Decode(&msg); err != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				return nil, fmt.Errorf("%s: %w", method, err)
			}
			if msg.JSONRPC != "2.0" {
				return nil, fmt.Errorf("invalid JSON-RPC version")
			}
			if msg.ID == nil && msg.Method != "" {
				continue
			}
			if msg.ID == nil || *msg.ID != id {
				return nil, fmt.Errorf("unexpected response to %s", method)
			}
			if msg.Error != nil {
				return nil, fmt.Errorf("%s (%d): %s", method, msg.Error.Code, msg.Error.Message)
			}
			return msg.Result, nil
		}
	}
	description, err := call(1, "plugin.describe", struct{}{})
	if err != nil {
		return nil, err
	}
	var desc struct {
		Name, Version string
		Extensions    []string
	}
	if json.Unmarshal(description, &desc) != nil || desc.Name == "" {
		return nil, fmt.Errorf("invalid plugin description")
	}
	params := map[string]any{
		"source_path": o.SourcePath, "book_id": o.BookID, "revision_id": o.RevisionID,
		"options": map[string]any{
			"section_min_runes": o.SectionMinRunes, "section_max_runes": o.SectionMaxRunes,
			"original_name": o.OriginalName, "sha256": o.SHA256,
		},
	}
	result, err := call(2, "plugin.parse", params)
	if err != nil {
		return nil, err
	}
	var file string
	if json.Unmarshal(result, &file) != nil {
		var obj struct {
			Path string `json:"doc_ir_path"`
		}
		if err := json.Unmarshal(result, &obj); err != nil {
			return nil, err
		}
		file = obj.Path
	}
	if file != "" {
		f, openErr := os.Open(file)
		if openErr != nil {
			return nil, openErr
		}
		data, readErr := io.ReadAll(io.LimitReader(f, maxPluginOutputBytes+1))
		_ = f.Close()
		if readErr != nil {
			return nil, readErr
		}
		if int64(len(data)) > maxPluginOutputBytes {
			return nil, fmt.Errorf("plugin doc_ir_path exceeds max size (%d > %d)", len(data), maxPluginOutputBytes)
		}
		result = data
	}
	var d model.CanonicalDocument
	if err := json.Unmarshal(result, &d); err != nil {
		return nil, err
	}
	if err := validatePlugin(&d, o); err != nil {
		return nil, err
	}
	d.Revision.ParserName = p.Name()
	d.Revision.ParserVer = desc.Version
	if o.TitleOverride != "" {
		d.Book.Title = o.TitleOverride
	}
	if o.AuthorOverride != "" {
		d.Book.Author = o.AuthorOverride
	}
	if o.GenreOverride != "" {
		d.Book.Genre = o.GenreOverride
	}
	return &d, nil
}

func validatePlugin(d *model.CanonicalDocument, o ParseOptions) error {
	book, rev := d.Book.BookID, d.Revision.RevisionID
	if d.SchemaVersion == "" || book == "" || rev == "" || len(d.Blocks) == 0 || o.BookID != "" && book != o.BookID || o.RevisionID != "" && rev != o.RevisionID || d.Revision.BookID != book {
		return fmt.Errorf("invalid plugin document identity or empty document")
	}
	sections := map[string]bool{}
	members := map[string]string{}
	for _, s := range d.Sections {
		if s.SectionID == "" || sections[s.SectionID] || len(s.BlockIDs) == 0 || s.BookID != book || s.RevisionID != rev {
			return fmt.Errorf("invalid section %q", s.SectionID)
		}
		sections[s.SectionID] = true
		for _, id := range s.BlockIDs {
			if members[id] != "" {
				return fmt.Errorf("duplicate block %q", id)
			}
			members[id] = s.SectionID
		}
	}
	notes := map[string]bool{}
	for i := range d.Footnotes {
		n := &d.Footnotes[i]
		if n.BlockID == "" || notes[n.BlockID] || members[n.BlockID] != "" || n.Kind != model.BlockFootnote || n.RefByBlockID != "" && members[n.RefByBlockID] == "" {
			return fmt.Errorf("invalid footnote %q", n.BlockID)
		}
		n.NormText, n.NormToRaw = anchor.Normalize(n.RawText)
		notes[n.BlockID] = true
	}
	for i := range d.Blocks {
		b := &d.Blocks[i]
		if b.BlockID == "" || b.SectionID == "" || members[b.BlockID] != b.SectionID || b.RawText == "" || b.Kind == "" || b.BookID != book || b.RevisionID != rev {
			return fmt.Errorf("invalid block %q", b.BlockID)
		}
		delete(members, b.BlockID)
		for _, ref := range b.FootnoteRefs {
			if !notes[ref.FootnoteID] {
				return fmt.Errorf("unknown note %q", ref.FootnoteID)
			}
		}
		b.NormText, b.NormToRaw = anchor.Normalize(b.RawText)
	}
	if len(members) != 0 {
		return fmt.Errorf("missing plugin blocks")
	}
	return nil
}
