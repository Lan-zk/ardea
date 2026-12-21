package agent

import (
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/workspace"
)

// EventKind identifies incremental lifecycle events emitted by Runner.Run.
type EventKind string

const (
	EventTurnStart EventKind = "turn_start"
	EventToolStart EventKind = "tool_start"
	EventToolEnd   EventKind = "tool_end"
	EventTextDelta EventKind = "text_delta"
	EventTextReset EventKind = "text_reset"
	EventTurnEnd   EventKind = "turn_end"
)

// Event carries one streaming update from the Pi-style research agent loop.
type Event struct {
	Kind    EventKind
	Tool    string
	Summary string
	Delta   string
	Text    string
	Error   string
	Result  *RunResult
}

// HistoryTurn represents one prior conversation turn passed into Runner.Run.
type HistoryTurn struct {
	Role    string
	Content string
}

// RunRequest configures a research agent Q&A turn.
type RunRequest struct {
	Question         string
	History          []HistoryTurn
	BookIDs          []string
	Scope            model.Scope
	SelectedEvidence []workspace.QueryRef
	Model            string
	MaxSteps         int
	MaxToolCalls     int
	MaxEvidenceRunes int
	MaxWindow        int
	OnEvent          func(Event)
}

// RunResult returns the verified answer, citations, tool trace, and accounting.
type RunResult struct {
	Question        string                     `json:"question"`
	Answer          string                     `json:"answer"`
	CitedAnchorIDs  []string                   `json:"cited_anchor_ids,omitempty"`
	QueryRefs       []workspace.QueryRef       `json:"query_refs,omitempty"`
	OutOfScopeHints []string                   `json:"out_of_scope_hints,omitempty"`
	Trace           []workspace.AgentTraceStep `json:"trace,omitempty"`
	SpentUSD        float64                    `json:"spent_usd"`
	Model           string                     `json:"model,omitempty"`
	PartialReason   string                     `json:"partial_reason,omitempty"`
}
