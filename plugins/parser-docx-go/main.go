package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"encoding/xml"
	"flag"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	maxDocumentXMLBytes = 64 << 20
	maxTotalTextBytes   = 64 << 20
)

type request struct {
	Version int    `json:"protocol_version"`
	Source  string `json:"source_path"`
	Output  string `json:"output_path"`
	Format  string `json:"format"`
}
type block struct {
	Kind  string `json:"kind"`
	Text  string `json:"raw_text"`
	Level int    `json:"heading_level,omitempty"`
}
type document struct {
	Version int     `json:"protocol_version"`
	Blocks  []block `json:"blocks"`
}

type invalid string

func (e invalid) Error() string { return string(e) }

// Walk runs in document order, including runs wrapped in hyperlinks.
func (doc *document) UnmarshalXML(d *xml.Decoder, root xml.StartElement) error {
	if root.Name.Local != "document" {
		return invalid("expected Word document")
	}
	var text strings.Builder
	var level, depth int
	var rows, cells, paragraphs []string
	for {
		tok, err := d.Token()
		if err != nil {
			return err
		}
		switch v := tok.(type) {
		case xml.StartElement:
			switch v.Name.Local {
			case "tbl":
				depth++
				if depth > 1 {
					return invalid("nested tables are unsupported")
				}
				rows = nil
			case "tr":
				cells = nil
			case "tc":
				paragraphs = nil
			case "p":
				text.Reset()
				level = 0
			case "pStyle":
				for _, a := range v.Attr {
					if a.Name.Local == "val" {
						n, ok := strings.CutPrefix(a.Value, "Heading")
						if ok && len(n) == 1 && n[0] >= '1' && n[0] <= '6' {
							level = int(n[0] - '0')
						}
					}
				}
			case "t":
				var s string
				if err := d.DecodeElement(&s, &v); err != nil {
					return err
				}
				text.WriteString(s)
			case "tab":
				text.WriteByte('\t')
			case "br", "cr":
				text.WriteByte('\n')
			}
		case xml.EndElement:
			if v.Name == root.Name {
				return nil
			}
			switch v.Name.Local {
			case "p":
				s := strings.TrimSpace(text.String())
				if s == "" {
					continue
				}
				if depth > 0 {
					paragraphs = append(paragraphs, s)
					continue
				}
				kind := "paragraph"
				if level > 0 {
					kind = "heading"
				}
				doc.Blocks = append(doc.Blocks, block{kind, s, level})
			case "tc":
				cells = append(cells, strings.Join(paragraphs, "\n"))
			case "tr":
				rows = append(rows, strings.Join(cells, "\t"))
			case "tbl":
				depth--
				if s := strings.Join(rows, "\n"); strings.TrimSpace(s) != "" {
					doc.Blocks = append(doc.Blocks, block{Kind: "table", Text: s})
				}
			}
		}
	}
}

func writeJSON(path string, value any) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".docx-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(value)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}

func run(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var req request
	if err := json.Unmarshal(data, &req); err != nil {
		return err
	}
	if req.Version != 1 || req.Format != "docx" || !filepath.IsLocal(req.Source) || !filepath.IsLocal(req.Output) || filepath.Clean(req.Source) == filepath.Clean(req.Output) {
		return invalid("expected file-batch v1 DOCX request with distinct local paths")
	}
	dir := filepath.Dir(path)
	os.Stderr.WriteString(`ARDEA_PROGRESS {"percent":10,"message":"Reading DOCX"}` + "\n")
	z, err := zip.OpenReader(filepath.Join(dir, req.Source))
	if err != nil {
		return err
	}
	defer z.Close()
	f, err := z.Open("word/document.xml")
	if err != nil {
		return err
	}
	defer f.Close()
	rawXML, err := io.ReadAll(io.LimitReader(f, maxDocumentXMLBytes+1))
	if err != nil {
		return err
	}
	if len(rawXML) > maxDocumentXMLBytes {
		return invalid("word/document.xml exceeds size limit")
	}
	doc := document{Version: 1}
	if err := xml.NewDecoder(bytes.NewReader(rawXML)).Decode(&doc); err != nil {
		return err
	}
	if len(doc.Blocks) == 0 {
		return invalid("no text extracted")
	}
	totalText := 0
	for _, b := range doc.Blocks {
		totalText += len(b.Text)
		if totalText > maxTotalTextBytes {
			return invalid("extracted text exceeds size limit")
		}
	}
	if cache := os.Getenv("ARDEA_PLUGIN_DATA_DIR"); cache != "" {
		if err := os.MkdirAll(cache, 0700); err != nil {
			return err
		}
		if err := writeJSON(filepath.Join(cache, "state.json"), map[string]int{"blocks": len(doc.Blocks)}); err != nil {
			return err
		}
	}
	if err := writeJSON(filepath.Join(dir, req.Output), doc); err != nil {
		return err
	}
	os.Stderr.WriteString(`ARDEA_PROGRESS {"percent":100,"message":"Extraction complete"}` + "\n")
	return nil
}

func main() {
	path := flag.String("request", "", "file-batch request.json")
	flag.Parse()
	if err := run(*path); err != nil {
		os.Stderr.WriteString(err.Error() + "\n")
		os.Exit(1)
	}
}
