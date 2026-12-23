package ipc

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"hyprflow/internal/engine"
	"hyprflow/internal/protocol"
	"hyprflow/internal/store"
)

type Server struct {
	eng          *engine.Engine
	controlSock  string
	callbackSock string
	ctrlLn       net.Listener
	cbLn         net.Listener
}

func NewServer(eng *engine.Engine, controlSock, callbackSock string) *Server {
	return &Server{
		eng:          eng,
		controlSock:  controlSock,
		callbackSock: callbackSock,
	}
}

func (s *Server) Start() error {
	for _, p := range []string{s.controlSock, s.callbackSock} {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			return err
		}
		_ = os.Remove(p)
	}

	var err error
	s.ctrlLn, err = net.Listen("unix", s.controlSock)
	if err != nil {
		return fmt.Errorf("listen control sock %s: %w", s.controlSock, err)
	}
	_ = os.Chmod(s.controlSock, 0o600)

	s.cbLn, err = net.Listen("unix", s.callbackSock)
	if err != nil {
		_ = s.ctrlLn.Close()
		return fmt.Errorf("listen callback sock %s: %w", s.callbackSock, err)
	}
	_ = os.Chmod(s.callbackSock, 0o600)

	go s.acceptControl()
	go s.acceptCallback()
	return nil
}

func (s *Server) Close() {
	if s.ctrlLn != nil {
		_ = s.ctrlLn.Close()
		_ = os.Remove(s.controlSock)
	}
	if s.cbLn != nil {
		_ = s.cbLn.Close()
		_ = os.Remove(s.callbackSock)
	}
}

func (s *Server) acceptControl() {
	for {
		conn, err := s.ctrlLn.Accept()
		if err != nil {
			return
		}
		go s.handleControlConn(conn)
	}
}

func (s *Server) acceptCallback() {
	for {
		conn, err := s.cbLn.Accept()
		if err != nil {
			return
		}
		go s.handleCallbackConn(conn)
	}
}

func (s *Server) handleCallbackConn(conn net.Conn) {
	defer conn.Close()
	data, err := io.ReadAll(io.LimitReader(conn, 2*1024*1024))
	if err != nil || len(data) == 0 {
		return
	}
	var rep protocol.ReportPayload
	if err := json.Unmarshal(data, &rep); err != nil {
		_, _ = fmt.Fprintf(conn, `{"ok":false,"error":%q}`+"\n", err.Error())
		return
	}
	if err := s.eng.HandleReport(rep); err != nil {
		_, _ = fmt.Fprintf(conn, `{"ok":false,"error":%q}`+"\n", err.Error())
		return
	}
	_, _ = io.WriteString(conn, `{"ok":true}`+"\n")
}

func (s *Server) handleControlConn(conn net.Conn) {
	defer conn.Close()
	r := bufio.NewReader(conn)
	firstLine, err := r.ReadString('\n')
	if err != nil {
		return
	}
	fields := strings.Fields(strings.TrimSpace(firstLine))
	if len(fields) == 0 {
		return
	}

	switch fields[0] {
	case protocol.ModeRPC:
		s.serveRPC(r, conn)
	case protocol.ModeAttach:
		// ATTACH <task_id> <client_id> <rows> <cols>
		if len(fields) < 5 {
			_ = protocol.WriteFrame(conn, protocol.FrameError, []byte("invalid ATTACH handshake"))
			return
		}
		taskID := fields[1]
		clientID := fields[2]
		rows, _ := strconv.Atoi(fields[3])
		cols, _ := strconv.Atoi(fields[4])
		rw := struct {
			io.Reader
			io.Writer
		}{Reader: r, Writer: conn}
		if err := s.eng.AttachTask(taskID, clientID, rw, uint16(rows), uint16(cols)); err != nil {
			_ = protocol.WriteFrame(conn, protocol.FrameError, []byte(err.Error()))
		}
	case protocol.ModeSubscribe:
		// SUBSCRIBE <wf_id|*> <after_seq>
		wfFilter := ""
		var afterSeq int64
		if len(fields) >= 2 && fields[1] != "*" {
			wfFilter = fields[1]
		}
		if len(fields) >= 3 {
			afterSeq, _ = strconv.ParseInt(fields[2], 10, 64)
		}
		s.serveSubscribe(wfFilter, afterSeq, conn)
	}
}

func (s *Server) serveSubscribe(wfFilter string, afterSeq int64, conn net.Conn) {
	enc := json.NewEncoder(conn)
	if afterSeq >= 0 {
		if backlog, err := s.eng.ListEventsAfter(wfFilter, afterSeq, 200); err == nil {
			for _, ev := range backlog {
				if err := enc.Encode(ev); err != nil {
					return
				}
			}
		}
	}
	ch, unsub := s.eng.SubscribeEvents()
	defer unsub()
	for ev := range ch {
		if wfFilter != "" && ev.WfID != wfFilter {
			continue
		}
		if err := enc.Encode(ev); err != nil {
			return
		}
	}
}

func (s *Server) serveRPC(r *bufio.Reader, w io.Writer) {
	enc := json.NewEncoder(w)
	for {
		line, err := r.ReadBytes('\n')
		if err != nil {
			return
		}
		trimmed := strings.TrimSpace(string(line))
		if trimmed == "" {
			continue
		}
		var req protocol.RPCRequest
		if err := json.Unmarshal([]byte(trimmed), &req); err != nil {
			_ = enc.Encode(protocol.RPCResponse{OK: false, Error: "invalid json: " + err.Error()})
			continue
		}
		res, derr := s.dispatchRPC(req.Method, req.Params)
		if derr != nil {
			_ = enc.Encode(protocol.RPCResponse{ID: req.ID, OK: false, Error: derr.Error()})
			continue
		}
		raw, _ := json.Marshal(res)
		_ = enc.Encode(protocol.RPCResponse{ID: req.ID, OK: true, Result: raw})
	}
}

func (s *Server) dispatchRPC(method string, params json.RawMessage) (any, error) {
	switch method {
	case "workflow.create":
		var p struct {
			DisplayName string `json:"display_name"`
			Workdir     string `json:"workdir"`
		}
		_ = json.Unmarshal(params, &p)
		return s.eng.CreateWorkflow(p.DisplayName, p.Workdir)

	case "workflow.list":
		return s.eng.ListWorkflows()

	case "workflow.state":
		var p struct {
			WfID             string `json:"wf_id"`
			RecentEvents     int    `json:"recent_events"`
			AckNotifications bool   `json:"ack_notifications"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		return s.eng.GetWorkflowStateWithOptions(p.WfID, p.RecentEvents, p.AckNotifications)

	case "notifications.ack":
		var p struct {
			WfID string `json:"wf_id"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		n, err := s.eng.AckMasterNotifications(p.WfID)
		return map[string]any{"ok": true, "acked": n}, err

	case "workflow.rename":
		var p struct {
			WfID        string `json:"wf_id"`
			DisplayName string `json:"display_name"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		return map[string]bool{"ok": true}, s.eng.RenameWorkflow(p.WfID, p.DisplayName)

	case "workflow.load_template":
		var p struct {
			YAML        string `json:"yaml"`
			Workdir     string `json:"workdir"`
			DisplayName string `json:"display_name"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		return s.eng.LoadTemplate([]byte(p.YAML), p.Workdir, p.DisplayName)

	case "master.ensure":
		var p struct {
			WfID    string `json:"wf_id"`
			Adapter string `json:"adapter"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		return s.eng.EnsureMasterTask(p.WfID, p.Adapter)

	case "task.upsert":
		var tk store.Task
		if err := json.Unmarshal(params, &tk); err != nil {
			return nil, err
		}
		return s.eng.UpsertTask(tk)

	case "task.link":
		var p struct {
			WfID       string `json:"wf_id"`
			FromTaskID string `json:"from_task_id"`
			ToTaskID   string `json:"to_task_id"`
			Condition  string `json:"condition"`
			MaxLoops   int    `json:"max_loops"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		return map[string]bool{"ok": true}, s.eng.LinkTasks(p.WfID, p.FromTaskID, p.ToTaskID, p.Condition, p.MaxLoops)

	case "task.unlink":
		var p struct {
			WfID       string `json:"wf_id"`
			FromTaskID string `json:"from_task_id"`
			ToTaskID   string `json:"to_task_id"`
			Condition  string `json:"condition"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		return map[string]bool{"ok": true}, s.eng.UnlinkTasks(p.WfID, p.FromTaskID, p.ToTaskID, p.Condition)

	case "task.delete":
		var p struct {
			TaskID string `json:"task_id"`
			Force  bool   `json:"force"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		return map[string]bool{"ok": true}, s.eng.DeleteTask(p.TaskID, p.Force)

	case "task.rename":
		var p struct {
			TaskID      string `json:"task_id"`
			DisplayName string `json:"display_name"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		return map[string]bool{"ok": true}, s.eng.RenameTask(p.TaskID, p.DisplayName)

	case "task.dispatch":
		var req engine.DispatchRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, err
		}
		return s.eng.DispatchTask(req)

	case "task.control":
		var p struct {
			TaskID string `json:"task_id"`
			Action string `json:"action"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		return map[string]bool{"ok": true}, s.eng.ControlTask(p.TaskID, p.Action)

	case "task.resolve_gate":
		var p struct {
			TaskID       string `json:"task_id"`
			Decision     string `json:"decision"`
			Feedback     string `json:"feedback"`
			LoopToTaskID string `json:"loop_to_task_id"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		return map[string]bool{"ok": true}, s.eng.ResolveGate(p.TaskID, p.Decision, p.Feedback, p.LoopToTaskID)

	case "task.send":
		var p struct {
			TaskID  string `json:"task_id"`
			Message string `json:"message"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		return map[string]bool{"ok": true}, s.eng.SendToTask(p.TaskID, p.Message)

	case "task.tail":
		var p struct {
			TaskID string `json:"task_id"`
			Lines  int    `json:"lines"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		out, err := s.eng.TailTaskPTY(p.TaskID, p.Lines)
		return map[string]string{"output": out}, err

	case "artifact.read":
		var p struct {
			ArtifactID string `json:"artifact_id"`
			Path       string `json:"path"`
			MaxBytes   int    `json:"max_bytes"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		content, err := s.eng.ReadArtifact(p.ArtifactID, p.Path, p.MaxBytes)
		return map[string]string{"content": content}, err

	case "decision.record":
		var p struct {
			WfID        string `json:"wf_id"`
			Content     string `json:"content"`
			SupersedeID int64  `json:"supersede_id"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		return s.eng.RecordDecision(p.WfID, p.Content, p.SupersedeID)

	case "report.submit":
		var rep protocol.ReportPayload
		if err := json.Unmarshal(params, &rep); err != nil {
			return nil, err
		}
		return map[string]bool{"ok": true}, s.eng.HandleReport(rep)

	case "task.get":
		var p struct {
			TaskID string `json:"task_id"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		return s.eng.GetTaskDetail(p.TaskID)

	case "workflow.gates":
		return s.eng.ListPendingGates()

	case "system.ping":
		return s.eng.Ping(), nil

	case "status.summary":
		return s.eng.StatusSummary()

	default:
		return nil, fmt.Errorf("unknown rpc method %q", method)
	}
}
