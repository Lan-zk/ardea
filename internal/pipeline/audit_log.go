package pipeline

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// LLMAuditRecord is a compact, replayable summary of one LLM stage decision.
// It intentionally stores digests and rejected/downgraded reasons rather than
// full prompts or source text.
type LLMAuditRecord struct {
	Time         string   `json:"time"`
	Phase        string   `json:"phase"`
	PromptHash   string   `json:"prompt_hash,omitempty"`
	InputDigest  string   `json:"input_digest,omitempty"`
	Model        string   `json:"model,omitempty"`
	OutputDigest string   `json:"output_digest,omitempty"`
	Accepted     int      `json:"accepted"`
	Rejected     []string `json:"rejected,omitempty"`
	Downgraded   []string `json:"downgraded,omitempty"`
}

var auditFileMu sync.Mutex

func (e *Engine) appendLLMAudit(rec LLMAuditRecord) {
	if e == nil || e.Lib == nil || e.Lib.Root == "" {
		return
	}
	rec.Time = time.Now().UTC().Format(time.RFC3339Nano)
	data, err := json.Marshal(rec)
	if err != nil {
		return
	}
	dir := filepath.Join(e.Lib.Root, "build", "audit")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	path := filepath.Join(dir, "llm-decisions.jsonl")
	auditFileMu.Lock()
	defer auditFileMu.Unlock()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	_, _ = f.Write(append(data, '\n'))
	_ = f.Close()
}
