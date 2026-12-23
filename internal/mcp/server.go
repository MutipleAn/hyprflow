package mcp

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"

	"hyprflow/internal/ipc"
	"hyprflow/internal/protocol"
)

type ServerConfig struct {
	Role         string // "master" | "worker"
	WfID         string
	RunID        string
	AttemptToken string
	ControlSock  string
}

type jsonRPCReq struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type jsonRPCResp struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *jsonRPCErr     `json:"error,omitempty"`
}

type jsonRPCErr struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type toolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

type Server struct {
	cfg    ServerConfig
	client *ipc.Client
}

func NewServer(cfg ServerConfig) *Server {
	return &Server{
		cfg:    cfg,
		client: ipc.NewClient(cfg.ControlSock),
	}
}

func (s *Server) ServeStdio() error {
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 64*1024), 8*1024*1024)
	enc := json.NewEncoder(os.Stdout)

	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var req jsonRPCReq
		if err := json.Unmarshal(line, &req); err != nil {
			continue
		}
		// Notifications have no ID and must not receive a response.
		if len(req.ID) == 0 || string(req.ID) == "null" {
			continue
		}
		resp := s.handle(req)
		if err := enc.Encode(resp); err != nil {
			return err
		}
	}
	if err := scanner.Err(); err != nil && err != io.EOF {
		return err
	}
	return nil
}

func (s *Server) handle(req jsonRPCReq) jsonRPCResp {
	switch req.Method {
	case "initialize":
		return jsonRPCResp{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": "2024-11-05",
				"capabilities": map[string]any{
					"tools": map[string]any{},
				},
				"serverInfo": map[string]any{
					"name":    "hyprflow-mcp-" + s.cfg.Role,
					"version": "0.1.0",
				},
			},
		}

	case "ping":
		return jsonRPCResp{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}}

	case "tools/list":
		return jsonRPCResp{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{"tools": s.listTools()},
		}

	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return jsonRPCResp{JSONRPC: "2.0", ID: req.ID, Error: &jsonRPCErr{Code: -32602, Message: err.Error()}}
		}
		text, isErr := s.callTool(p.Name, p.Arguments)
		return jsonRPCResp{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"content": []map[string]any{{"type": "text", "text": text}},
				"isError": isErr,
			},
		}

	default:
		return jsonRPCResp{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &jsonRPCErr{Code: -32601, Message: "method not found: " + req.Method},
		}
	}
}

func (s *Server) listTools() []toolDef {
	if s.cfg.Role == "worker" {
		return workerTools()
	}
	return masterTools()
}

func (s *Server) callTool(name string, args json.RawMessage) (string, bool) {
	if s.cfg.Role == "worker" {
		return s.callWorkerTool(name, args)
	}
	return s.callMasterTool(name, args)
}

func (s *Server) callWorkerTool(name string, args json.RawMessage) (string, bool) {
	switch name {
	case "flow_report_progress":
		var a struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(args, &a)
		err := s.client.Call("report.submit", protocol.ReportPayload{
			Protocol:     "flow.report/v1",
			RunID:        s.cfg.RunID,
			AttemptToken: s.cfg.AttemptToken,
			Status:       "progress",
			Summary:      a.Message,
		}, nil)
		if err != nil {
			return err.Error(), true
		}
		return "Progress heartbeat recorded.", false

	case "flow_report_result":
		var a struct {
			Status    string                    `json:"status"`
			Verdict   string                    `json:"verdict"`
			Summary   string                    `json:"summary"`
			Artifacts []protocol.ReportArtifact `json:"artifacts"`
		}
		if err := json.Unmarshal(args, &a); err != nil {
			return err.Error(), true
		}
		err := s.client.Call("report.submit", protocol.ReportPayload{
			Protocol:     "flow.report/v1",
			RunID:        s.cfg.RunID,
			AttemptToken: s.cfg.AttemptToken,
			Status:       a.Status,
			Verdict:      a.Verdict,
			Summary:      a.Summary,
			Artifacts:    a.Artifacts,
		}, nil)
		if err != nil {
			return err.Error(), true
		}
		return "Completion report accepted by flowd.", false

	default:
		return "unknown worker tool: " + name, true
	}
}

func (s *Server) callMasterTool(name string, args json.RawMessage) (string, bool) {
	var rawResult json.RawMessage
	var err error

	switch name {
	case "flow_get_state":
		var a struct {
			IncludeRecentEvents int  `json:"include_recent_events"`
			AckNotifications    bool `json:"ack_notifications"`
		}
		_ = json.Unmarshal(args, &a)
		if a.IncludeRecentEvents <= 0 {
			a.IncludeRecentEvents = 15
		}
		err = s.client.Call("workflow.state", map[string]any{
			"wf_id":             s.cfg.WfID,
			"recent_events":     a.IncludeRecentEvents,
			"ack_notifications": a.AckNotifications,
		}, &rawResult)

	case "flow_read_artifact":
		var a map[string]any
		_ = json.Unmarshal(args, &a)
		err = s.client.Call("artifact.read", a, &rawResult)

	case "flow_tail_pty":
		var a map[string]any
		_ = json.Unmarshal(args, &a)
		err = s.client.Call("task.tail", a, &rawResult)

	case "flow_record_decision":
		var a struct {
			Content     string `json:"content"`
			SupersedeID int64  `json:"supersede_id"`
		}
		_ = json.Unmarshal(args, &a)
		err = s.client.Call("decision.record", map[string]any{
			"wf_id":        s.cfg.WfID,
			"content":      a.Content,
			"supersede_id": a.SupersedeID,
		}, &rawResult)

	case "flow_upsert_task":
		var a map[string]any
		_ = json.Unmarshal(args, &a)
		if a == nil {
			a = map[string]any{}
		}
		a["wf_id"] = s.cfg.WfID
		if v, ok := a["task_id"]; ok {
			a["id"] = v
		}
		err = s.client.Call("task.upsert", a, &rawResult)

	case "flow_link_tasks":
		var a map[string]any
		_ = json.Unmarshal(args, &a)
		if a == nil {
			a = map[string]any{}
		}
		a["wf_id"] = s.cfg.WfID
		err = s.client.Call("task.link", a, &rawResult)

	case "flow_unlink_tasks":
		var a map[string]any
		_ = json.Unmarshal(args, &a)
		if a == nil {
			a = map[string]any{}
		}
		a["wf_id"] = s.cfg.WfID
		err = s.client.Call("task.unlink", a, &rawResult)

	case "flow_delete_task":
		var a map[string]any
		_ = json.Unmarshal(args, &a)
		err = s.client.Call("task.delete", a, &rawResult)

	case "flow_rename":
		var a struct {
			TargetType  string `json:"target_type"`
			TargetID    string `json:"target_id"`
			DisplayName string `json:"display_name"`
		}
		_ = json.Unmarshal(args, &a)
		if a.TargetType == "workflow" {
			tid := a.TargetID
			if tid == "" {
				tid = s.cfg.WfID
			}
			err = s.client.Call("workflow.rename", map[string]any{"wf_id": tid, "display_name": a.DisplayName}, &rawResult)
		} else {
			err = s.client.Call("task.rename", map[string]any{"task_id": a.TargetID, "display_name": a.DisplayName}, &rawResult)
		}

	case "flow_dispatch_task":
		var a map[string]any
		_ = json.Unmarshal(args, &a)
		err = s.client.Call("task.dispatch", a, &rawResult)

	case "flow_control_task":
		var a map[string]any
		_ = json.Unmarshal(args, &a)
		err = s.client.Call("task.control", a, &rawResult)

	case "flow_resolve_gate":
		var a map[string]any
		_ = json.Unmarshal(args, &a)
		err = s.client.Call("task.resolve_gate", a, &rawResult)

	case "flow_send_to_task":
		var a map[string]any
		_ = json.Unmarshal(args, &a)
		err = s.client.Call("task.send", a, &rawResult)

	default:
		return "unknown master tool: " + name, true
	}

	if err != nil {
		return err.Error(), true
	}
	pretty, perr := json.MarshalIndent(rawResult, "", "  ")
	if perr != nil {
		return fmt.Sprintf("%s", string(rawResult)), false
	}
	return string(pretty), false
}

func objSchema(props map[string]any, required []string) map[string]any {
	s := map[string]any{
		"type":       "object",
		"properties": props,
	}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func workerTools() []toolDef {
	return []toolDef{
		{
			Name:        "flow_report_progress",
			Description: "Report a brief non-terminal progress heartbeat for the current task run.",
			InputSchema: objSchema(map[string]any{
				"message": map[string]any{"type": "string", "description": "Short progress update"},
			}, []string{"message"}),
		},
		{
			Name:        "flow_report_result",
			Description: "Submit final structured completion report for the current task run.",
			InputSchema: objSchema(map[string]any{
				"status":  map[string]any{"type": "string", "enum": []string{"done", "need_human", "blocked", "failed"}},
				"verdict": map[string]any{"type": "string", "enum": []string{"pass", "reject", ""}},
				"summary": map[string]any{"type": "string", "description": "Concise summary of findings or changes"},
				"artifacts": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"role": map[string]any{"type": "string"},
							"path": map[string]any{"type": "string"},
						},
						"required": []string{"role", "path"},
					},
				},
			}, []string{"status", "summary"}),
		},
	}
}

func masterTools() []toolDef {
	return []toolDef{
		{
			Name:        "flow_get_state",
			Description: "Retrieve full snapshot of current workflow (tasks, DAG edges, gates, artifact index, active decisions, locks, unread_notifications). Set ack_notifications=true when consuming [flowd 通知].",
			InputSchema: objSchema(map[string]any{
				"include_recent_events": map[string]any{"type": "integer", "description": "Number of recent events (default 15)"},
				"ack_notifications":     map[string]any{"type": "boolean", "description": "Mark current unread_notifications as acknowledged after reading"},
			}, nil),
		},
		{
			Name:        "flow_read_artifact",
			Description: "Read content of a specific artifact by artifact_id or path.",
			InputSchema: objSchema(map[string]any{
				"artifact_id": map[string]any{"type": "string"},
				"path":        map[string]any{"type": "string"},
				"max_bytes":   map[string]any{"type": "integer"},
			}, nil),
		},
		{
			Name:        "flow_tail_pty",
			Description: "Fetch the last N ANSI-stripped lines from a task's Raw PTY buffer for diagnostics.",
			InputSchema: objSchema(map[string]any{
				"task_id": map[string]any{"type": "string"},
				"lines":   map[string]any{"type": "integer"},
			}, []string{"task_id"}),
		},
		{
			Name:        "flow_record_decision",
			Description: "Persist a long-term workflow constraint to SQLite & decisions.md so it survives /clear.",
			InputSchema: objSchema(map[string]any{
				"content":      map[string]any{"type": "string"},
				"supersede_id": map[string]any{"type": "integer"},
			}, []string{"content"}),
		},
		{
			Name:        "flow_upsert_task",
			Description: "Create or update a task node in the current workflow. Note: kind='gate' is a passive human-approval pause point (runs NO agent; put a worker before gate for summarization/writing).",
			InputSchema: objSchema(map[string]any{
				"task_id":            map[string]any{"type": "string", "description": "Omit to create new task"},
				"display_name":       map[string]any{"type": "string"},
				"kind":               map[string]any{"type": "string", "enum": []string{"worker", "gate"}},
				"adapter":            map[string]any{"type": "string", "description": "Adapter key in adapters.toml (claude/qoder/agy/mock)"},
				"host":               map[string]any{"type": "string", "description": "'local' or 'ssh://<host>'"},
				"context_mode":       map[string]any{"type": "string", "enum": []string{"fresh", "resume"}},
				"locks":              map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"expected_artifacts": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"notify_master":      map[string]any{"type": "boolean", "description": "Enqueue a Master inbox notification when this task completes (leaf branches notify automatically)"},
				"workdir":            map[string]any{"type": "string"},
				"instruction":        map[string]any{"type": "string"},
			}, []string{"display_name", "kind"}),
		},
		{
			Name:        "flow_link_tasks",
			Description: "Create a dependency or bounded loop edge between two tasks.",
			InputSchema: objSchema(map[string]any{
				"from_task_id": map[string]any{"type": "string"},
				"to_task_id":   map[string]any{"type": "string"},
				"condition":    map[string]any{"type": "string", "enum": []string{"on_pass", "on_reject", "on_fix", "always"}},
				"max_loops":    map[string]any{"type": "integer", "description": "Required (>0) for any cycle back-edge"},
			}, []string{"from_task_id", "to_task_id"}),
		},
		{
			Name:        "flow_unlink_tasks",
			Description: "Remove an existing edge between two tasks (omit condition to remove all edges between them).",
			InputSchema: objSchema(map[string]any{
				"from_task_id": map[string]any{"type": "string"},
				"to_task_id":   map[string]any{"type": "string"},
				"condition":    map[string]any{"type": "string", "enum": []string{"on_pass", "on_reject", "on_fix", "always"}},
			}, []string{"from_task_id", "to_task_id"}),
		},
		{
			Name:        "flow_delete_task",
			Description: "Delete a task node and its edges.",
			InputSchema: objSchema(map[string]any{
				"task_id": map[string]any{"type": "string"},
				"force":   map[string]any{"type": "boolean"},
			}, []string{"task_id"}),
		},
		{
			Name:        "flow_rename",
			Description: "Rename a workflow or task display name without disrupting running PTYs.",
			InputSchema: objSchema(map[string]any{
				"target_type":  map[string]any{"type": "string", "enum": []string{"workflow", "task"}},
				"target_id":    map[string]any{"type": "string"},
				"display_name": map[string]any{"type": "string"},
			}, []string{"target_type", "display_name"}),
		},
		{
			Name:        "flow_dispatch_task",
			Description: "Dispatch a task node for execution with optional input artifacts and context mode.",
			InputSchema: objSchema(map[string]any{
				"task_id":            map[string]any{"type": "string"},
				"instruction":        map[string]any{"type": "string"},
				"input_artifact_ids": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"context_mode":       map[string]any{"type": "string", "enum": []string{"fresh", "resume"}},
			}, []string{"task_id"}),
		},
		{
			Name:        "flow_control_task",
			Description: "Pause, resume, cancel, or retry a task.",
			InputSchema: objSchema(map[string]any{
				"task_id": map[string]any{"type": "string"},
				"action":  map[string]any{"type": "string", "enum": []string{"pause", "resume", "cancel", "retry"}},
			}, []string{"task_id", "action"}),
		},
		{
			Name:        "flow_resolve_gate",
			Description: "Approve or reject a gate_pending node, optionally looping back with feedback.",
			InputSchema: objSchema(map[string]any{
				"task_id":         map[string]any{"type": "string"},
				"decision":        map[string]any{"type": "string", "enum": []string{"approve", "reject"}},
				"feedback":        map[string]any{"type": "string"},
				"loop_to_task_id": map[string]any{"type": "string"},
			}, []string{"task_id", "decision"}),
		},
		{
			Name:        "flow_send_to_task",
			Description: "Send a targeted message (@node) to a running interactive task PTY, or wake it in resume mode.",
			InputSchema: objSchema(map[string]any{
				"task_id": map[string]any{"type": "string"},
				"message": map[string]any{"type": "string"},
			}, []string{"task_id", "message"}),
		},
	}
}
