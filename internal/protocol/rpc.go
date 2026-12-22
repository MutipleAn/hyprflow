package protocol

import "encoding/json"

// Control socket connection mode preambles.
const (
	ModeRPC       = "RPC"
	ModeAttach    = "ATTACH"
	ModeSubscribe = "SUBSCRIBE"
)

type RPCRequest struct {
	ID     string          `json:"id,omitempty"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}

type RPCResponse struct {
	ID     string          `json:"id,omitempty"`
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  string          `json:"error,omitempty"`
}

type ReportArtifact struct {
	Role string `json:"role"`
	Path string `json:"path"`
}

// ReportPayload implements flow.report/v1 for Level 1 structured completion reporting.
type ReportPayload struct {
	Protocol     string           `json:"protocol"`
	WfID         string           `json:"wf_id,omitempty"`
	TaskID       string           `json:"task_id,omitempty"`
	RunID        string           `json:"run_id"`
	AttemptToken string           `json:"attempt_token"`
	Status       string           `json:"status"`  // done | need_human | blocked | failed | progress
	Verdict      string           `json:"verdict"` // pass | reject | ""
	Summary      string           `json:"summary"`
	Artifacts    []ReportArtifact `json:"artifacts,omitempty"`
}

type StatusSummary struct {
	Host      string `json:"host"`
	Active    int    `json:"active"`
	Gates     int    `json:"gates"`
	Failed    int    `json:"failed"`
	ViewsOpen int    `json:"views_open"`
}
