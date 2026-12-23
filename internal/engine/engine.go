package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"hyprflow/internal/adapter"
	"hyprflow/internal/id"
	"hyprflow/internal/protocol"
	"hyprflow/internal/store"
	"hyprflow/internal/transport"
)

type Config struct {
	Store            *store.Store
	Transport        *transport.Manager
	Adapters         *adapter.Config
	ControlSock      string
	CallbackSock     string
	FlowBin          string
	StateDir         string
	MasterNotifyIdle time.Duration // PTY idle threshold before auto-delivering inbox notices (default 4s)
	MasterNotifyTick time.Duration // background inbox delivery poll interval (default 2s)
}

type WorkflowState struct {
	Workflow            store.Workflow             `json:"workflow"`
	Tasks               []store.Task               `json:"tasks"`
	Edges               []store.TaskEdge           `json:"edges"`
	Artifacts           []store.Artifact           `json:"artifacts"`
	Decisions           []store.Decision           `json:"decisions"`
	Locks               []store.ResourceLock       `json:"locks"`
	UnreadNotifications []store.MasterNotification `json:"unread_notifications,omitempty"`
	Events              []store.Event              `json:"recent_events,omitempty"`
}

type DispatchRequest struct {
	TaskID           string   `json:"task_id"`
	Instruction      string   `json:"instruction,omitempty"`
	InputArtifactIDs []string `json:"input_artifact_ids,omitempty"`
	ContextMode      string   `json:"context_mode,omitempty"`
	Force            bool     `json:"force,omitempty"`
}

type Engine struct {
	cfg Config

	mu               sync.Mutex
	pendingQueued    map[string]DispatchRequest // task_id -> queued dispatch waiting for mutex lock
	activeRunMeta    map[string]activeRun       // run_id -> live metadata
	subMu            sync.RWMutex
	subscribers      map[chan store.Event]struct{}
	notifyMu         sync.Mutex
	masterNotifyIdle time.Duration
	masterNotifyTick time.Duration
	stopNotify       chan struct{}
	closeOnce        sync.Once
}

type activeRun struct {
	wfID        string
	taskID      string
	host        string
	ptyID       string
	artifactDir string
	reportFile  string
	stopWatch   chan struct{}
}

func New(cfg Config) *Engine {
	if cfg.FlowBin == "" {
		if exe, err := os.Executable(); err == nil {
			cfg.FlowBin = exe
		} else {
			cfg.FlowBin = "flow"
		}
	}
	idleThreshold := cfg.MasterNotifyIdle
	if idleThreshold <= 0 {
		idleThreshold = 4 * time.Second
	}
	tickInterval := cfg.MasterNotifyTick
	if tickInterval <= 0 {
		tickInterval = 2 * time.Second
	}
	eng := &Engine{
		cfg:              cfg,
		pendingQueued:    make(map[string]DispatchRequest),
		activeRunMeta:    make(map[string]activeRun),
		subscribers:      make(map[chan store.Event]struct{}),
		masterNotifyIdle: idleThreshold,
		masterNotifyTick: tickInterval,
		stopNotify:       make(chan struct{}),
	}
	go eng.masterNotifyLoop()
	return eng
}

// Close stops background engine loops (such as master inbox delivery).
func (e *Engine) Close() {
	e.closeOnce.Do(func() {
		close(e.stopNotify)
	})
}

func (e *Engine) wfDataDir(wfID string) string {
	return filepath.Join(e.cfg.StateDir, "workflows", wfID)
}

func (e *Engine) emit(wfID, taskID, eventType string, payload any) {
	ev, err := e.cfg.Store.AppendEvent(wfID, taskID, eventType, payload)
	if err != nil {
		return
	}
	e.subMu.RLock()
	for ch := range e.subscribers {
		select {
		case ch <- ev:
		default:
		}
	}
	e.subMu.RUnlock()
}

func (e *Engine) SubscribeEvents() (chan store.Event, func()) {
	ch := make(chan store.Event, 128)
	e.subMu.Lock()
	e.subscribers[ch] = struct{}{}
	e.subMu.Unlock()
	unsub := func() {
		e.subMu.Lock()
		delete(e.subscribers, ch)
		e.subMu.Unlock()
		close(ch)
	}
	return ch, unsub
}

func (e *Engine) ListEventsAfter(wfID string, afterSeq int64, limit int) ([]store.Event, error) {
	return e.cfg.Store.ListEventsAfter(wfID, afterSeq, limit)
}

// --- Workflows ---

func (e *Engine) defaultWorkdir() string {
	if e.cfg.Adapters != nil {
		return e.cfg.Adapters.EffectiveDefaultWorkdir()
	}
	wd, _ := os.Getwd()
	return wd
}

func (e *Engine) CreateWorkflow(displayName, workdir string) (store.Workflow, error) {
	if strings.TrimSpace(displayName) == "" {
		displayName = "workflow"
	}
	workdir = adapter.ExpandHome(workdir)
	if workdir == "" {
		workdir = e.defaultWorkdir()
	}
	wf := store.Workflow{
		ID:          id.New("wf"),
		DisplayName: displayName,
		Workdir:     workdir,
		Status:      "idle",
	}
	if err := e.cfg.Store.CreateWorkflow(wf); err != nil {
		return store.Workflow{}, err
	}
	_ = os.MkdirAll(e.wfDataDir(wf.ID), 0o755)
	e.emit(wf.ID, "", "workflow.created", map[string]any{"display_name": wf.DisplayName, "workdir": wf.Workdir})
	return wf, nil
}

func (e *Engine) ListWorkflows() ([]store.Workflow, error) {
	return e.cfg.Store.ListWorkflows()
}

func (e *Engine) RenameWorkflow(wfID, displayName string) error {
	if strings.TrimSpace(displayName) == "" {
		return errors.New("display_name cannot be empty")
	}
	if err := e.cfg.Store.RenameWorkflow(wfID, displayName); err != nil {
		return err
	}
	e.emit(wfID, "", "rename", map[string]any{"target_type": "workflow", "target_id": wfID, "display_name": displayName})
	return nil
}

func (e *Engine) GetWorkflowState(wfID string, recentEvents int) (WorkflowState, error) {
	return e.GetWorkflowStateWithOptions(wfID, recentEvents, false)
}

func (e *Engine) GetWorkflowStateWithOptions(wfID string, recentEvents int, ackNotifications bool) (WorkflowState, error) {
	wf, err := e.cfg.Store.GetWorkflow(wfID)
	if err != nil {
		return WorkflowState{}, err
	}
	tasks, err := e.cfg.Store.ListTasksByWorkflow(wfID)
	if err != nil {
		return WorkflowState{}, err
	}
	edges, err := e.cfg.Store.ListEdgesByWorkflow(wfID)
	if err != nil {
		return WorkflowState{}, err
	}
	arts, err := e.cfg.Store.ListArtifactsByWorkflow(wfID)
	if err != nil {
		return WorkflowState{}, err
	}
	decs, err := e.cfg.Store.ListActiveDecisions(wfID)
	if err != nil {
		return WorkflowState{}, err
	}
	locks, err := e.cfg.Store.ListLocks()
	if err != nil {
		return WorkflowState{}, err
	}
	unread, _ := e.cfg.Store.ListUnreadMasterNotifications(wfID)
	if ackNotifications && len(unread) > 0 {
		_, _ = e.cfg.Store.AckMasterNotifications(wfID)
	}
	var evs []store.Event
	if recentEvents > 0 {
		evs, _ = e.cfg.Store.ListRecentEvents(wfID, recentEvents)
	}
	return WorkflowState{
		Workflow:            wf,
		Tasks:               tasks,
		Edges:               edges,
		Artifacts:           arts,
		Decisions:           decs,
		Locks:               locks,
		UnreadNotifications: unread,
		Events:              evs,
	}, nil
}

func (e *Engine) AckMasterNotifications(wfID string) (int64, error) {
	return e.cfg.Store.AckMasterNotifications(wfID)
}

// --- Tasks & Edges ---

func (e *Engine) UpsertTask(t store.Task) (store.Task, error) {
	if t.WfID == "" {
		return store.Task{}, errors.New("wf_id is required")
	}
	if _, err := e.cfg.Store.GetWorkflow(t.WfID); err != nil {
		return store.Task{}, fmt.Errorf("workflow %s: %w", t.WfID, err)
	}
	if t.ID == "" {
		t.ID = id.New("tk")
	}
	if t.Kind == "" {
		t.Kind = "worker"
	}
	if t.DisplayName == "" {
		t.DisplayName = t.ID
	}
	if err := e.cfg.Store.UpsertTask(t); err != nil {
		return store.Task{}, err
	}
	saved, err := e.cfg.Store.GetTask(t.ID)
	if err != nil {
		return store.Task{}, err
	}
	e.emit(t.WfID, t.ID, "task.upserted", map[string]any{"display_name": saved.DisplayName, "kind": saved.Kind, "host": saved.Host})
	return saved, nil
}

func (e *Engine) RenameTask(taskID, displayName string) error {
	if strings.TrimSpace(displayName) == "" {
		return errors.New("display_name cannot be empty")
	}
	tk, err := e.cfg.Store.GetTask(taskID)
	if err != nil {
		return err
	}
	if err := e.cfg.Store.RenameTask(taskID, displayName); err != nil {
		return err
	}
	e.emit(tk.WfID, taskID, "rename", map[string]any{"target_type": "task", "target_id": taskID, "display_name": displayName})
	return nil
}

func (e *Engine) LinkTasks(wfID, fromID, toID, condition string, maxLoops int) error {
	if fromID == toID {
		return errors.New("cannot link a task to itself")
	}
	if condition == "" {
		condition = "on_pass"
	}
	if condition != "on_pass" && condition != "on_reject" && condition != "on_fix" && condition != "always" {
		return fmt.Errorf("invalid edge condition %q", condition)
	}
	// Reject unbounded cycles: any back-edge creating a cycle must declare max_loops > 0.
	edges, err := e.cfg.Store.ListEdgesByWorkflow(wfID)
	if err != nil {
		return err
	}
	if maxLoops <= 0 && createsCycle(edges, fromID, toID) {
		return errors.New("edge creates an unbounded cycle; specify max_loops > 0 to enable safe loop circuit-breaking")
	}

	if err := e.cfg.Store.UpsertEdge(store.TaskEdge{
		WfID:       wfID,
		FromTaskID: fromID,
		ToTaskID:   toID,
		Condition:  condition,
		MaxLoops:   maxLoops,
	}); err != nil {
		return err
	}
	e.emit(wfID, fromID, "edge.linked", map[string]any{
		"from": fromID, "to": toID, "condition": condition, "max_loops": maxLoops,
	})
	return nil
}

func (e *Engine) UnlinkTasks(wfID, fromID, toID, condition string) error {
	if wfID == "" || fromID == "" || toID == "" {
		return errors.New("wf_id, from_task_id, and to_task_id are required")
	}
	if condition != "" && condition != "on_pass" && condition != "on_reject" && condition != "on_fix" && condition != "always" {
		return fmt.Errorf("invalid edge condition %q", condition)
	}
	deleted, err := e.cfg.Store.DeleteEdge(wfID, fromID, toID, condition)
	if err != nil {
		return err
	}
	if deleted == 0 {
		return errors.New("edge not found")
	}
	e.emit(wfID, fromID, "edge.unlinked", map[string]any{
		"from": fromID, "to": toID, "condition": condition, "deleted": deleted,
	})
	return nil
}

func createsCycle(edges []store.TaskEdge, fromID, toID string) bool {
	adj := make(map[string][]string)
	for _, ed := range edges {
		adj[ed.FromTaskID] = append(adj[ed.FromTaskID], ed.ToTaskID)
	}
	// If fromID is already reachable from toID, adding fromID -> toID forms a cycle.
	visited := map[string]bool{}
	queue := []string{toID}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if cur == fromID {
			return true
		}
		if visited[cur] {
			continue
		}
		visited[cur] = true
		queue = append(queue, adj[cur]...)
	}
	return false
}

func (e *Engine) DeleteTask(taskID string, force bool) error {
	tk, err := e.cfg.Store.GetTask(taskID)
	if err != nil {
		return err
	}
	if tk.Status == "running" {
		if !force {
			return errors.New("task is currently running; pass force=true to cancel and delete")
		}
		_ = e.ControlTask(taskID, "cancel")
	}
	if err := e.cfg.Store.DeleteTask(taskID); err != nil {
		return err
	}
	e.emit(tk.WfID, taskID, "task.deleted", map[string]any{"task_id": taskID})
	return nil
}

// --- Master Agent Lazy Spawn ---

func (e *Engine) EnsureMasterTask(wfID, adapterOverride string) (store.Task, error) {
	wf, err := e.cfg.Store.GetWorkflow(wfID)
	if err != nil {
		return store.Task{}, err
	}

	if wf.MasterTaskID != "" {
		if tk, err := e.cfg.Store.GetTask(wf.MasterTaskID); err == nil {
			if tk.CurrentRunID != "" {
				if run, rerr := e.cfg.Store.GetRun(tk.CurrentRunID); rerr == nil && run.Status == "running" {
					if _, alive := e.cfg.Transport.IdleDuration(tk.Host, run.PtyID); alive {
						return tk, nil
					}
					// Stale run left over from a previous flowd process: close it cleanly before re-spawning.
					_ = e.cfg.Store.FinishRun(run.ID, "done", "", "master session lost across daemon restart", nil)
					_ = e.cfg.Store.UpdateTaskStatus(tk.ID, "idle", run.ID)
				}
			}
			// Re-spawn exited or stale master session transparently
			if err := e.spawnMasterSession(wf, tk); err != nil {
				return store.Task{}, err
			}
			return e.cfg.Store.GetTask(tk.ID)
		}
	}

	adName := adapterOverride
	if adName == "" {
		adName = e.cfg.Adapters.DefaultMaster
	}
	tk, err := e.UpsertTask(store.Task{
		WfID:        wfID,
		DisplayName: "Master Agent",
		Kind:        "master",
		Adapter:     adName,
		Host:        "local",
		Workdir:     wf.Workdir,
		ContextMode: "resume",
	})
	if err != nil {
		return store.Task{}, err
	}
	if err := e.cfg.Store.SetWorkflowMasterTask(wfID, tk.ID); err != nil {
		return store.Task{}, err
	}
	if err := e.spawnMasterSession(wf, tk); err != nil {
		return store.Task{}, err
	}
	return e.cfg.Store.GetTask(tk.ID)
}

func (e *Engine) spawnMasterSession(wf store.Workflow, tk store.Task) error {
	prof, err := e.cfg.Adapters.Get(tk.Adapter)
	if err != nil {
		return err
	}
	// Master Agent always runs interactively inside Raw PTY.
	prof.Mode = "interactive"

	runID := id.New("run")
	tok := id.Token()
	runDir := filepath.Join(e.wfDataDir(wf.ID), "runs", runID)
	mcpCfgPath := filepath.Join(runDir, "mcp_config.json")
	if err := adapter.WriteMCPConfig(mcpCfgPath, e.cfg.FlowBin, e.cfg.ControlSock, "master", wf.ID, "", ""); err != nil {
		return fmt.Errorf("write master mcp config: %w", err)
	}

	// Ensure decisions.md exists on disk for /clear recovery.
	decs, _ := e.cfg.Store.ListActiveDecisions(wf.ID)
	_ = adapter.WriteDecisionsMarkdown(e.wfDataDir(wf.ID), decs)

	workdir := tk.Workdir
	if workdir == "" {
		workdir = wf.Workdir
	}
	cmdArgs, err := adapter.RenderMasterCommand(prof, map[string]string{
		"mcp_config": mcpCfgPath,
		"workdir":    workdir,
		"wf_id":      wf.ID,
		"run_id":     runID,
	})
	if err != nil {
		return err
	}

	ptyID := "pty_" + runID
	run := store.TaskRun{
		ID:           runID,
		WfID:         wf.ID,
		TaskID:       tk.ID,
		AttemptToken: tok,
		Status:       "running",
		PtyID:        ptyID,
	}
	if err := e.cfg.Store.CreateRun(run); err != nil {
		return err
	}
	_ = e.cfg.Store.UpdateTaskStatus(tk.ID, "running", runID)

	env := []string{
		"FLOW_ROLE=master",
		"FLOW_WF_ID=" + wf.ID,
		"FLOW_TASK_ID=" + tk.ID,
		"FLOW_RUN_ID=" + runID,
		"FLOW_SOCK=" + e.cfg.ControlSock,
		"FLOW_MCP_CONFIG=" + mcpCfgPath,
	}
	for k, v := range prof.Env {
		env = append(env, k+"="+v)
	}
	err = e.cfg.Transport.Spawn(transport.SpawnSpec{
		SessionID: ptyID,
		Host:      "local",
		Cmd:       cmdArgs,
		Workdir:   workdir,
		Env:       env,
		OnInput:   func() { _ = e.cfg.Store.MarkRunHumanIntervened(runID) },
		OnExit: func(code int) {
			ec := code
			_ = e.cfg.Store.FinishRun(runID, "done", "", "Master session closed", &ec)
			_ = e.cfg.Store.UpdateTaskStatus(tk.ID, "idle", runID)
			e.emit(wf.ID, tk.ID, "task.status", map[string]any{"status": "idle", "run_id": runID, "exit_code": code})
		},
	})
	if err != nil {
		ec := -1
		_ = e.cfg.Store.FinishRun(runID, "failed", "", err.Error(), &ec)
		_ = e.cfg.Store.UpdateTaskStatus(tk.ID, "failed", runID)
		return err
	}
	e.emit(wf.ID, tk.ID, "master.started", map[string]any{"run_id": runID, "adapter": tk.Adapter})
	return nil
}

// --- Dispatch & Mutex Locking ---

func (e *Engine) DispatchTask(req DispatchRequest) (store.TaskRun, error) {
	tk, err := e.cfg.Store.GetTask(req.TaskID)
	if err != nil {
		return store.TaskRun{}, err
	}
	wf, err := e.cfg.Store.GetWorkflow(tk.WfID)
	if err != nil {
		return store.TaskRun{}, err
	}

	if !req.Force {
		if edges, eerr := e.cfg.Store.ListEdgesByWorkflow(wf.ID); eerr == nil {
			if tasks, terr := e.cfg.Store.ListTasksByWorkflow(wf.ID); terr == nil {
				taskByID := make(map[string]store.Task, len(tasks))
				for _, t := range tasks {
					taskByID[t.ID] = t
				}
				if unmet := listUnmetUpstreams(tk.ID, edges, taskByID); len(unmet) > 0 {
					return store.TaskRun{}, fmt.Errorf("upstream dependencies not done (%s); complete them first or pass force=true", strings.Join(unmet, ", "))
				}
			}
		}
	}

	if tk.Kind == "gate" {
		_ = e.cfg.Store.UpdateTaskStatus(tk.ID, "gate_pending", "")
		_ = e.cfg.Store.UpdateWorkflowStatus(wf.ID, "waiting_gate")
		e.emit(wf.ID, tk.ID, "gate.hit", map[string]any{"display_name": tk.DisplayName, "reason": "human approval required"})
		e.enqueueMasterNotification(wf.ID, tk.ID, "gate.hit", fmt.Sprintf("%s (gate_pending)", tk.DisplayName), req.InputArtifactIDs)
		return store.TaskRun{}, nil
	}

	prof, err := e.cfg.Adapters.Get(tk.Adapter)
	if err != nil {
		return store.TaskRun{}, err
	}
	if err := adapter.ValidateRequiredEnv(prof); err != nil {
		return store.TaskRun{}, fmt.Errorf("adapter %q preflight failed: %w", tk.Adapter, err)
	}

	runID := id.New("run")
	tok := id.Token()

	// Cross-Workflow Mutex Lock Check
	if len(tk.Locks) > 0 {
		acquired, busyKey, lerr := e.cfg.Store.TryAcquireLocks(tk.Locks, wf.ID, tk.ID, runID)
		if lerr != nil {
			return store.TaskRun{}, lerr
		}
		if !acquired {
			e.mu.Lock()
			e.pendingQueued[tk.ID] = req
			e.mu.Unlock()
			_ = e.cfg.Store.UpdateTaskStatus(tk.ID, "queued_lock", "")
			e.emit(wf.ID, tk.ID, "lock.wait", map[string]any{"lock_key": busyKey, "display_name": tk.DisplayName})
			return store.TaskRun{ID: "", WfID: wf.ID, TaskID: tk.ID, Status: "queued_lock"}, nil
		}
	}

	// Prepare isolated run directory, prompt.md, and worker MCP config
	runDir := filepath.Join(e.wfDataDir(wf.ID), "runs", runID)
	artDir := filepath.Join(e.wfDataDir(wf.ID), "artifacts", tk.ID, runID)
	reportFile := filepath.Join(runDir, "report.json")
	mcpCfgPath := filepath.Join(runDir, "mcp_worker.json")
	_ = adapter.WriteMCPConfig(mcpCfgPath, e.cfg.FlowBin, e.cfg.ControlSock, "worker", wf.ID, runID, tok)

	inputArts := e.resolveInputArtifacts(wf.ID, req.InputArtifactIDs)
	decs, _ := e.cfg.Store.ListActiveDecisions(wf.ID)

	ctxMode := tk.ContextMode
	if req.ContextMode != "" {
		ctxMode = req.ContextMode
	}
	tk.ContextMode = ctxMode

	promptPath, err := adapter.WritePromptFile(adapter.PromptParams{
		RunDir:         runDir,
		Workflow:       wf,
		Task:           tk,
		RunID:          runID,
		AttemptToken:   tok,
		Instruction:    req.Instruction,
		InputArtifacts: inputArts,
		Decisions:      decs,
		CallbackSock:   e.cfg.CallbackSock,
		ReportFile:     reportFile,
		ArtifactDir:    artDir,
		ReportChannel:  prof.ReportChannel,
	})
	if err != nil {
		_, _ = e.cfg.Store.ReleaseLocksByRun(runID)
		return store.TaskRun{}, fmt.Errorf("write prompt: %w", err)
	}

	// Sync input artifacts for remote SSH nodes
	if strings.HasPrefix(tk.Host, "ssh://") {
		paths := []string{promptPath}
		for _, a := range inputArts {
			paths = append(paths, a.Path)
		}
		remoteInputDir := fmt.Sprintf("/tmp/flow-in-%s", runID)
		if err := e.cfg.Transport.SyncInputs(tk.Host, paths, remoteInputDir); err != nil {
			_, _ = e.cfg.Store.ReleaseLocksByRun(runID)
			return store.TaskRun{}, fmt.Errorf("sync ssh inputs: %w", err)
		}
	}

	workdir := tk.Workdir
	if workdir == "" {
		workdir = wf.Workdir
	}
	promptBrief := fmt.Sprintf("Read and execute all instructions in %s, then submit completion per its reporting protocol.", promptPath)
	cmdArgs, err := adapter.RenderCommand(prof, ctxMode, tk.SessionID, map[string]string{
		"prompt_file":  promptPath,
		"prompt_brief": promptBrief,
		"mcp_config":   mcpCfgPath,
		"workdir":      workdir,
		"session_id":   tk.SessionID,
		"run_id":       runID,
		"report_file":  reportFile,
	})
	if err != nil {
		_, _ = e.cfg.Store.ReleaseLocksByRun(runID)
		return store.TaskRun{}, err
	}

	ptyID := "pty_" + runID
	run := store.TaskRun{
		ID:           runID,
		WfID:         wf.ID,
		TaskID:       tk.ID,
		AttemptToken: tok,
		Status:       "running",
		PromptPath:   promptPath,
		PtyID:        ptyID,
	}
	if err := e.cfg.Store.CreateRun(run); err != nil {
		_, _ = e.cfg.Store.ReleaseLocksByRun(runID)
		return store.TaskRun{}, err
	}
	_ = e.cfg.Store.UpdateTaskStatus(tk.ID, "running", runID)
	_ = e.cfg.Store.UpdateWorkflowStatus(wf.ID, "running")

	stopWatch := make(chan struct{})
	e.mu.Lock()
	e.activeRunMeta[runID] = activeRun{
		wfID:        wf.ID,
		taskID:      tk.ID,
		host:        tk.Host,
		ptyID:       ptyID,
		artifactDir: artDir,
		reportFile:  reportFile,
		stopWatch:   stopWatch,
	}
	e.mu.Unlock()

	env := []string{
		"FLOW_WF_ID=" + wf.ID,
		"FLOW_TASK_ID=" + tk.ID,
		"FLOW_RUN_ID=" + runID,
		"FLOW_ATTEMPT_TOKEN=" + tok,
		"FLOW_PROMPT_FILE=" + promptPath,
		"FLOW_REPORT_FILE=" + reportFile,
		"FLOW_ARTIFACT_DIR=" + artDir,
		"FLOW_CALLBACK_SOCK=" + e.cfg.CallbackSock,
		"FLOW_SOCK=" + e.cfg.ControlSock,
	}
	for k, v := range prof.Env {
		env = append(env, k+"="+v)
	}

	err = e.cfg.Transport.Spawn(transport.SpawnSpec{
		SessionID:    ptyID,
		Host:         tk.Host,
		Cmd:          cmdArgs,
		Workdir:      workdir,
		Env:          env,
		CallbackSock: e.cfg.CallbackSock,
		ReportFile:   reportFile,
		OnInput: func() {
			_ = e.cfg.Store.MarkRunHumanIntervened(runID)
		},
		OnExit: func(exitCode int) {
			e.handleProcessExit(runID, exitCode)
		},
	})
	if err != nil {
		e.cleanupRunMeta(runID)
		_, _ = e.cfg.Store.ReleaseLocksByRun(runID)
		ec := -1
		_ = e.cfg.Store.FinishRun(runID, "failed", "", err.Error(), &ec)
		_ = e.cfg.Store.UpdateTaskStatus(tk.ID, "failed", runID)
		e.emit(wf.ID, tk.ID, "task.status", map[string]any{"status": "failed", "error": err.Error()})
		e.wakeLockQueuedTasks()
		return store.TaskRun{}, err
	}

	// Start atomic report.json watcher (Level 1 zero-dependency fallback)
	go e.watchAtomicReportFile(runID, tok, reportFile, stopWatch)

	e.emit(wf.ID, tk.ID, "task.status", map[string]any{
		"status": "running", "run_id": runID, "host": tk.Host, "context_mode": ctxMode,
	})
	return run, nil
}

func (e *Engine) resolveInputArtifacts(wfID string, ids []string) []store.Artifact {
	if len(ids) == 0 {
		return nil
	}
	var out []store.Artifact
	for _, aid := range ids {
		if a, err := e.cfg.Store.GetArtifact(aid); err == nil && a.WfID == wfID {
			out = append(out, a)
		}
	}
	return out
}

func (e *Engine) watchAtomicReportFile(runID, token, reportFile string, stopCh <-chan struct{}) {
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-stopCh:
			return
		case <-ticker.C:
			raw, err := os.ReadFile(reportFile)
			if err != nil || len(raw) == 0 {
				continue
			}
			var rep protocol.ReportPayload
			if err := json.Unmarshal(raw, &rep); err != nil {
				continue
			}
			if rep.RunID == "" {
				rep.RunID = runID
			}
			if rep.AttemptToken == "" {
				rep.AttemptToken = token
			}
			_ = e.HandleReport(rep)
			return
		}
	}
}

// --- 3-Level Completion Reporting + Fencing Token Validation ---

func (e *Engine) HandleReport(rep protocol.ReportPayload) error {
	if rep.AttemptToken == "" {
		return errors.New("missing attempt_token")
	}
	run, err := e.cfg.Store.GetRunByToken(rep.AttemptToken)
	if err != nil {
		return fmt.Errorf("invalid attempt_token (stale or unknown run): %w", err)
	}
	if rep.RunID != "" && rep.RunID != run.ID {
		return errors.New("attempt_token does not match run_id")
	}
	// Fencing check: ignore reports for already finished/canceled runs.
	if run.Status != "running" {
		return fmt.Errorf("fencing rejected: run %s already in terminal state %q", run.ID, run.Status)
	}

	tk, err := e.cfg.Store.GetTask(run.TaskID)
	if err != nil {
		return err
	}
	// Fencing check: ensure this run is still the task's current attempt.
	if tk.CurrentRunID != "" && tk.CurrentRunID != run.ID {
		return fmt.Errorf("fencing rejected: task %s moved to newer run %s", tk.ID, tk.CurrentRunID)
	}

	// Progress heartbeat (non-terminal)
	if rep.Status == "progress" {
		_ = e.cfg.Store.UpdateRunSummary(run.ID, rep.Summary)
		e.emit(run.WfID, run.TaskID, "task.progress", map[string]any{"run_id": run.ID, "summary": rep.Summary})
		return nil
	}

	// Terminal report: register versioned artifacts first
	var newArtifactIDs []string
	for _, a := range rep.Artifacts {
		if a.Path == "" {
			continue
		}
		role := a.Role
		if role == "" {
			role = filepath.Base(a.Path)
		}
		hash := fileSHA256(a.Path)
		created, aerr := e.cfg.Store.CreateArtifact(store.Artifact{
			ID:     id.New("art"),
			WfID:   run.WfID,
			TaskID: run.TaskID,
			RunID:  run.ID,
			Role:   role,
			Path:   a.Path,
			SHA256: hash,
		})
		if aerr == nil {
			newArtifactIDs = append(newArtifactIDs, created.ID)
		}
	}

	e.cleanupRunMeta(run.ID)
	_ = e.cfg.Store.FinishRun(run.ID, rep.Status, rep.Verdict, rep.Summary, nil)

	// Release any cross-workflow locks held by this run
	released, _ := e.cfg.Store.ReleaseLocksByRun(run.ID)
	if len(released) > 0 {
		e.emit(run.WfID, run.TaskID, "lock.released", map[string]any{"locks": released})
	}

	switch rep.Status {
	case "done":
		_ = e.cfg.Store.UpdateTaskStatus(tk.ID, "done", run.ID)
		e.emit(run.WfID, tk.ID, "handoff", map[string]any{
			"status": "done", "verdict": rep.Verdict, "summary": rep.Summary, "artifacts": newArtifactIDs,
		})
		e.advanceDAG(tk, rep.Verdict, rep.Summary, newArtifactIDs)

	case "need_human":
		_ = e.cfg.Store.UpdateTaskStatus(tk.ID, "gate_pending", run.ID)
		_ = e.cfg.Store.UpdateWorkflowStatus(run.WfID, "waiting_gate")
		e.emit(run.WfID, tk.ID, "gate.hit", map[string]any{"reason": rep.Summary, "status": "need_human"})
		e.enqueueMasterNotification(run.WfID, tk.ID, "gate.hit", formatNoticeSummary(tk.DisplayName, "need_human", rep.Summary), newArtifactIDs)

	case "blocked", "failed":
		_ = e.cfg.Store.UpdateTaskStatus(tk.ID, rep.Status, run.ID)
		_ = e.cfg.Store.UpdateWorkflowStatus(run.WfID, "failed")
		e.emit(run.WfID, tk.ID, "task.status", map[string]any{"status": rep.Status, "summary": rep.Summary})
		e.enqueueMasterNotification(run.WfID, tk.ID, "task."+rep.Status, formatNoticeSummary(tk.DisplayName, rep.Status, rep.Summary), newArtifactIDs)

	default:
		_ = e.cfg.Store.UpdateTaskStatus(tk.ID, "failed", run.ID)
		e.emit(run.WfID, tk.ID, "task.status", map[string]any{"status": "failed", "summary": "unknown report status: " + rep.Status})
	}

	// Always attempt to wake lock-queued tasks across ALL workflows.
	if len(released) > 0 {
		e.wakeLockQueuedTasks()
	}
	return nil
}

// handleProcessExit implements Level 2 fallback when a oneshot process exits without calling Level 1 report.
func (e *Engine) handleProcessExit(runID string, exitCode int) {
	run, err := e.cfg.Store.GetRun(runID)
	if err != nil || run.Status != "running" {
		return // Already finalized via Level 1 report.
	}

	e.mu.Lock()
	meta, hasMeta := e.activeRunMeta[runID]
	e.mu.Unlock()

	if exitCode != 0 {
		_ = e.HandleReport(protocol.ReportPayload{
			Protocol:     "flow.report/v1",
			RunID:        run.ID,
			AttemptToken: run.AttemptToken,
			Status:       "failed",
			Summary:      fmt.Sprintf("process exited with code %d without explicit report", exitCode),
		})
		return
	}

	tk, err := e.cfg.Store.GetTask(run.TaskID)
	if err != nil {
		return
	}

	// Level 2 assertion: check declared expected_artifacts in artifactDir
	var found []protocol.ReportArtifact
	missing := false
	if hasMeta && len(tk.ExpectedArtifacts) > 0 {
		for _, name := range tk.ExpectedArtifacts {
			cand := filepath.Join(meta.artifactDir, name)
			if st, serr := os.Stat(cand); serr == nil && st.Size() > 0 {
				found = append(found, protocol.ReportArtifact{Role: name, Path: cand})
			} else {
				missing = true
			}
		}
	}

	if missing {
		_ = e.HandleReport(protocol.ReportPayload{
			Protocol:     "flow.report/v1",
			RunID:        run.ID,
			AttemptToken: run.AttemptToken,
			Status:       "need_human",
			Summary:      "process exited 0 but expected artifacts are missing",
		})
		return
	}

	_ = e.HandleReport(protocol.ReportPayload{
		Protocol:     "flow.report/v1",
		RunID:        run.ID,
		AttemptToken: run.AttemptToken,
		Status:       "done",
		Verdict:      "pass",
		Summary:      "completed via Level 2 exit-code & artifact check",
		Artifacts:    found,
	})
}

// advanceDAG evaluates outgoing edges, fan-in dependencies, and conditional loop circuit-breaking.
func (e *Engine) advanceDAG(fromTask store.Task, verdict, summary string, producedArtifactIDs []string) {
	edges, err := e.cfg.Store.ListEdgesByWorkflow(fromTask.WfID)
	if err != nil {
		return
	}
	tasks, err := e.cfg.Store.ListTasksByWorkflow(fromTask.WfID)
	if err != nil {
		return
	}
	taskByID := make(map[string]store.Task, len(tasks))
	for _, t := range tasks {
		taskByID[t.ID] = t
	}

	if verdict == "reject" {
		matchedReject := false
		for _, ed := range edges {
			if ed.FromTaskID != fromTask.ID || ed.Condition != "on_reject" {
				continue
			}
			matchedReject = true
			if ed.MaxLoops > 0 && ed.LoopCount >= ed.MaxLoops {
				// Loop circuit breaker tripped -> escalate to Human Gate
				_ = e.cfg.Store.UpdateTaskStatus(fromTask.ID, "gate_pending", fromTask.CurrentRunID)
				_ = e.cfg.Store.UpdateWorkflowStatus(fromTask.WfID, "waiting_gate")
				reason := fmt.Sprintf("max_loops (%d) reached on reject edge to %s", ed.MaxLoops, ed.ToTaskID)
				e.emit(fromTask.WfID, fromTask.ID, "gate.hit", map[string]any{
					"reason":    reason,
					"max_loops": ed.MaxLoops,
				})
				e.enqueueMasterNotification(fromTask.WfID, fromTask.ID, "gate.hit", formatNoticeSummary(fromTask.DisplayName, "gate_pending", reason), producedArtifactIDs)
				return
			}
			newCnt, _ := e.cfg.Store.IncrementEdgeLoopCount(ed.ID)
			e.emit(fromTask.WfID, ed.ToTaskID, "loop.triggered", map[string]any{
				"from": fromTask.ID, "to": ed.ToTaskID, "loop_count": newCnt, "max_loops": ed.MaxLoops,
			})
			target := taskByID[ed.ToTaskID]
			instr := target.Instruction
			if summary != "" {
				instr = fmt.Sprintf("%s\n\n[Feedback from %s (loop %d)]: %s", instr, fromTask.DisplayName, newCnt, summary)
			}
			_, _ = e.DispatchTask(DispatchRequest{
				TaskID:           ed.ToTaskID,
				Instruction:      instr,
				InputArtifactIDs: producedArtifactIDs,
				Force:            true,
			})
		}
		if !matchedReject {
			_ = e.cfg.Store.UpdateTaskStatus(fromTask.ID, "gate_pending", fromTask.CurrentRunID)
			_ = e.cfg.Store.UpdateWorkflowStatus(fromTask.WfID, "waiting_gate")
			e.emit(fromTask.WfID, fromTask.ID, "gate.hit", map[string]any{"reason": "verdict rejected with no on_reject edge"})
			e.enqueueMasterNotification(fromTask.WfID, fromTask.ID, "gate.hit", formatNoticeSummary(fromTask.DisplayName, "rejected", summary), producedArtifactIDs)
		}
		return
	}

	// Normal pass / always / on_fix advancement with fan-out & fan-in support
	hasForwardEdge := false
	for _, ed := range edges {
		if ed.FromTaskID != fromTask.ID {
			continue
		}
		if ed.Condition == "on_fix" {
			hasForwardEdge = true
			if ed.MaxLoops > 0 && ed.LoopCount >= ed.MaxLoops {
				_ = e.cfg.Store.UpdateTaskStatus(fromTask.ID, "gate_pending", fromTask.CurrentRunID)
				_ = e.cfg.Store.UpdateWorkflowStatus(fromTask.WfID, "waiting_gate")
				reason := fmt.Sprintf("max_loops (%d) reached on fix edge to %s", ed.MaxLoops, ed.ToTaskID)
				e.emit(fromTask.WfID, fromTask.ID, "gate.hit", map[string]any{
					"reason":    reason,
					"max_loops": ed.MaxLoops,
				})
				e.enqueueMasterNotification(fromTask.WfID, fromTask.ID, "gate.hit", formatNoticeSummary(fromTask.DisplayName, "gate_pending", reason), producedArtifactIDs)
				return
			}
			newCnt, _ := e.cfg.Store.IncrementEdgeLoopCount(ed.ID)
			e.emit(fromTask.WfID, ed.ToTaskID, "loop.triggered", map[string]any{
				"from": fromTask.ID, "to": ed.ToTaskID, "condition": "on_fix", "loop_count": newCnt, "max_loops": ed.MaxLoops,
			})
			target := taskByID[ed.ToTaskID]
			instr := target.Instruction
			if summary != "" {
				instr = fmt.Sprintf("%s\n\n[Fix Plan from %s (fix loop %d)]: %s", instr, fromTask.DisplayName, newCnt, summary)
			}
			_, _ = e.DispatchTask(DispatchRequest{
				TaskID:           ed.ToTaskID,
				Instruction:      instr,
				InputArtifactIDs: producedArtifactIDs,
				Force:            true,
			})
			continue
		}
		if ed.Condition != "on_pass" && ed.Condition != "always" {
			continue
		}
		hasForwardEdge = true
		if !isFanInReady(ed.ToTaskID, edges, taskByID) {
			continue
		}
		target := taskByID[ed.ToTaskID]
		if target.Status == "running" || target.Status == "paused" {
			continue
		}
		inputIDs := e.collectUpstreamArtifactIDs(fromTask.WfID, ed.ToTaskID, edges)
		_, _ = e.DispatchTask(DispatchRequest{
			TaskID:           ed.ToTaskID,
			InputArtifactIDs: inputIDs,
		})
	}

	// Notify Master on leaf branch completion or explicit notify_master flag.
	if fromTask.Kind == "worker" && (fromTask.NotifyMaster || !hasForwardEdge) {
		evType := "branch.done"
		if fromTask.NotifyMaster && hasForwardEdge {
			evType = "task.notify"
		}
		e.enqueueMasterNotification(fromTask.WfID, fromTask.ID, evType, formatNoticeSummary(fromTask.DisplayName, "done", summary), producedArtifactIDs)
	}

	// Check if entire workflow is done (untriggered pending on_reject-only handlers do not block completion)
	allDone := true
	hasWorker := false
	freshTasks, _ := e.cfg.Store.ListTasksByWorkflow(fromTask.WfID)
	for _, t := range freshTasks {
		if t.Kind == "master" {
			continue
		}
		hasWorker = true
		if t.Status != "done" {
			if t.Status == "pending" && isRejectOnlyHandler(t.ID, edges) {
				continue
			}
			allDone = false
			break
		}
	}
	if hasWorker && allDone {
		_ = e.cfg.Store.UpdateWorkflowStatus(fromTask.WfID, "done")
		e.emit(fromTask.WfID, "", "workflow.done", map[string]any{"wf_id": fromTask.WfID})
	}
}

// isRejectOnlyHandler reports whether taskID is only entered via on_reject edges (optional debug/recovery node).
func isRejectOnlyHandler(taskID string, edges []store.TaskEdge) bool {
	hasRejectIn := false
	for _, ed := range edges {
		if ed.ToTaskID != taskID {
			continue
		}
		if ed.Condition == "on_reject" {
			hasRejectIn = true
		} else {
			return false
		}
	}
	return hasRejectIn
}

func listUnmetUpstreams(targetID string, edges []store.TaskEdge, taskByID map[string]store.Task) []string {
	var unmet []string
	for _, ed := range edges {
		if ed.ToTaskID != targetID {
			continue
		}
		if ed.Condition != "on_pass" && ed.Condition != "always" {
			continue
		}
		up, ok := taskByID[ed.FromTaskID]
		if !ok {
			unmet = append(unmet, ed.FromTaskID+"(missing)")
			continue
		}
		if up.Status != "done" {
			label := up.DisplayName
			if label == "" {
				label = up.ID
			}
			unmet = append(unmet, fmt.Sprintf("%s=%s", label, up.Status))
		}
	}
	return unmet
}

func isFanInReady(targetID string, edges []store.TaskEdge, taskByID map[string]store.Task) bool {
	return len(listUnmetUpstreams(targetID, edges, taskByID)) == 0
}

func (e *Engine) collectUpstreamArtifactIDs(wfID, targetID string, edges []store.TaskEdge) []string {
	upSet := map[string]bool{}
	for _, ed := range edges {
		if ed.ToTaskID == targetID && (ed.Condition == "on_pass" || ed.Condition == "always") {
			upSet[ed.FromTaskID] = true
		}
	}
	arts, err := e.cfg.Store.ListArtifactsByWorkflow(wfID)
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, a := range arts {
		if !upSet[a.TaskID] {
			continue
		}
		key := a.TaskID + ":" + a.Role
		if seen[key] {
			continue // ListArtifactsByWorkflow is DESC by created_at; keep latest version per role
		}
		seen[key] = true
		out = append(out, a.ID)
	}
	return out
}

func (e *Engine) wakeLockQueuedTasks() {
	queued, err := e.cfg.Store.ListTasksByStatus("queued_lock")
	if err != nil || len(queued) == 0 {
		return
	}
	for _, tk := range queued {
		e.mu.Lock()
		req, ok := e.pendingQueued[tk.ID]
		if ok {
			delete(e.pendingQueued, tk.ID)
		} else {
			req = DispatchRequest{TaskID: tk.ID}
		}
		e.mu.Unlock()
		_, _ = e.DispatchTask(req)
	}
}

func (e *Engine) cleanupRunMeta(runID string) {
	e.mu.Lock()
	meta, ok := e.activeRunMeta[runID]
	if ok {
		delete(e.activeRunMeta, runID)
	}
	e.mu.Unlock()
	if ok && meta.stopWatch != nil {
		select {
		case <-meta.stopWatch:
		default:
			close(meta.stopWatch)
		}
	}
}

// --- Gate, Control, Send, Attach, Tail, Decisions, Artifacts ---

func (e *Engine) ResolveGate(taskID, decision, feedback, loopToTaskID string) error {
	tk, err := e.cfg.Store.GetTask(taskID)
	if err != nil {
		return err
	}
	if tk.Status != "gate_pending" {
		return fmt.Errorf("task %s is not in gate_pending state (current: %s)", taskID, tk.Status)
	}
	switch decision {
	case "approve":
		_ = e.cfg.Store.UpdateTaskStatus(tk.ID, "done", tk.CurrentRunID)
		_ = e.cfg.Store.UpdateWorkflowStatus(tk.WfID, "running")
		e.emit(tk.WfID, tk.ID, "gate.resolved", map[string]any{"decision": "approve", "feedback": feedback})
		e.advanceDAG(tk, "pass", feedback, nil)
		return nil
	case "reject":
		_ = e.cfg.Store.UpdateTaskStatus(tk.ID, "pending", tk.CurrentRunID)
		_ = e.cfg.Store.UpdateWorkflowStatus(tk.WfID, "running")
		e.emit(tk.WfID, tk.ID, "gate.resolved", map[string]any{"decision": "reject", "feedback": feedback, "loop_to": loopToTaskID})
		if loopToTaskID != "" {
			target, terr := e.cfg.Store.GetTask(loopToTaskID)
			if terr != nil {
				return terr
			}
			instr := target.Instruction
			if feedback != "" {
				instr = fmt.Sprintf("%s\n\n[Human Gate Feedback]: %s", instr, feedback)
			}
			_, err = e.DispatchTask(DispatchRequest{TaskID: loopToTaskID, Instruction: instr, Force: true})
			return err
		}
		e.advanceDAG(tk, "reject", feedback, nil)
		return nil
	default:
		return fmt.Errorf("invalid gate decision %q (expected approve or reject)", decision)
	}
}

func (e *Engine) ControlTask(taskID, action string) error {
	tk, err := e.cfg.Store.GetTask(taskID)
	if err != nil {
		return err
	}
	switch action {
	case "pause":
		_ = e.cfg.Store.UpdateTaskStatus(tk.ID, "paused", tk.CurrentRunID)
		e.emit(tk.WfID, tk.ID, "task.status", map[string]any{"status": "paused"})
	case "resume":
		_ = e.cfg.Store.UpdateTaskStatus(tk.ID, "pending", tk.CurrentRunID)
		e.emit(tk.WfID, tk.ID, "task.status", map[string]any{"status": "pending"})
	case "cancel":
		if tk.CurrentRunID != "" {
			if run, rerr := e.cfg.Store.GetRun(tk.CurrentRunID); rerr == nil && run.Status == "running" {
				_ = e.cfg.Transport.Kill(tk.Host, run.PtyID)
				e.cleanupRunMeta(run.ID)
				_ = e.cfg.Store.FinishRun(run.ID, "canceled", "", "canceled by control action", nil)
				_, _ = e.cfg.Store.ReleaseLocksByRun(run.ID)
				e.wakeLockQueuedTasks()
			}
		}
		_ = e.cfg.Store.UpdateTaskStatus(tk.ID, "failed", tk.CurrentRunID)
		e.emit(tk.WfID, tk.ID, "task.status", map[string]any{"status": "canceled"})
	case "retry":
		_, err = e.DispatchTask(DispatchRequest{TaskID: tk.ID})
		return err
	default:
		return fmt.Errorf("unknown control action %q", action)
	}
	return nil
}

func (e *Engine) SendToTask(taskID, message string) error {
	tk, err := e.cfg.Store.GetTask(taskID)
	if err != nil {
		return err
	}
	if tk.CurrentRunID != "" {
		if run, rerr := e.cfg.Store.GetRun(tk.CurrentRunID); rerr == nil && run.Status == "running" {
			// For local PTYs, verify the in-memory session is actually alive (e.g. after daemon restart).
			localDead := (tk.Host == "" || tk.Host == "local")
			if localDead {
				if _, alive := e.cfg.Transport.IdleDuration(tk.Host, run.PtyID); alive {
					localDead = false
				}
			}
			if !localDead {
				var sendErr error
				if !strings.ContainsAny(strings.TrimRight(message, "\r\n"), "\r\n") {
					sendErr = e.cfg.Transport.SendLine(tk.Host, run.PtyID, message)
				} else {
					payload := message
					if !strings.HasSuffix(payload, "\n") {
						payload += "\n"
					}
					sendErr = e.cfg.Transport.SendInput(tk.Host, run.PtyID, payload)
				}
				if sendErr != nil {
					return sendErr
				}
				e.emit(tk.WfID, tk.ID, "task.message", map[string]any{"message": message})
				return nil
			}
			_ = e.cfg.Store.FinishRun(run.ID, "done", "", "session lost across daemon restart", nil)
		}
	}
	// If dormant, wake up in resume mode with this message as instruction.
	_, err = e.DispatchTask(DispatchRequest{
		TaskID:      tk.ID,
		Instruction: message,
		ContextMode: "resume",
	})
	return err
}

// --- Master Inbox Notification Delivery ---

func formatNoticeSummary(displayName, status, detail string) string {
	base := fmt.Sprintf("%s (%s)", displayName, status)
	clean := truncateOneLine(detail, 140)
	if clean == "" {
		return base
	}
	return base + ": " + clean
}

func truncateOneLine(s string, maxRunes int) string {
	clean := strings.TrimSpace(strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ").Replace(s))
	if maxRunes <= 0 {
		return clean
	}
	runes := []rune(clean)
	if len(runes) <= maxRunes {
		return clean
	}
	return string(runes[:maxRunes]) + "..."
}

func (e *Engine) enqueueMasterNotification(wfID, taskID, eventType, summary string, artifactIDs []string) {
	var paths []string
	for _, aid := range artifactIDs {
		if a, err := e.cfg.Store.GetArtifact(aid); err == nil && a.Path != "" {
			paths = append(paths, a.Path)
		}
	}
	n, err := e.cfg.Store.EnqueueMasterNotification(store.MasterNotification{
		WfID:          wfID,
		TaskID:        taskID,
		EventType:     eventType,
		Summary:       summary,
		ArtifactPaths: paths,
	})
	if err != nil {
		return
	}
	e.emit(wfID, taskID, "master.inbox", map[string]any{
		"id":             n.ID,
		"event_type":     eventType,
		"summary":        summary,
		"artifact_paths": paths,
	})
}

func (e *Engine) masterNotifyLoop() {
	ticker := time.NewTicker(e.masterNotifyTick)
	defer ticker.Stop()
	for {
		select {
		case <-e.stopNotify:
			return
		case <-ticker.C:
			e.DeliverPendingMasterNotifications()
		}
	}
}

// DeliverPendingMasterNotifications flushes pending inbox notices to idle running Master PTYs.
// Busy or stopped Master sessions are left untouched until idle/reopened.
func (e *Engine) DeliverPendingMasterNotifications() int {
	e.notifyMu.Lock()
	defer e.notifyMu.Unlock()

	pending, err := e.cfg.Store.ListPendingMasterNotifications()
	if err != nil || len(pending) == 0 {
		return 0
	}

	byWf := make(map[string][]store.MasterNotification)
	var wfOrder []string
	for _, n := range pending {
		if _, exists := byWf[n.WfID]; !exists {
			wfOrder = append(wfOrder, n.WfID)
		}
		byWf[n.WfID] = append(byWf[n.WfID], n)
	}

	deliveredCount := 0
	for _, wfID := range wfOrder {
		items := byWf[wfID]
		wf, err := e.cfg.Store.GetWorkflow(wfID)
		if err != nil || wf.MasterTaskID == "" {
			continue
		}
		mtk, err := e.cfg.Store.GetTask(wf.MasterTaskID)
		if err != nil || mtk.Status != "running" || mtk.CurrentRunID == "" {
			continue
		}
		mrun, err := e.cfg.Store.GetRun(mtk.CurrentRunID)
		if err != nil || mrun.Status != "running" || mrun.PtyID == "" {
			continue
		}
		idle, alive := e.cfg.Transport.IdleDuration(mtk.Host, mrun.PtyID)
		if !alive || idle < e.masterNotifyIdle {
			continue
		}

		msg := buildMasterNotificationMessage(wfID, items)
		if err := e.cfg.Transport.SendLine(mtk.Host, mrun.PtyID, msg); err != nil {
			continue
		}
		ids := make([]int64, 0, len(items))
		for _, it := range items {
			ids = append(ids, it.ID)
		}
		if err := e.cfg.Store.MarkMasterNotificationsDelivered(ids); err != nil {
			continue
		}
		deliveredCount += len(ids)
		e.emit(wfID, mtk.ID, "master.notified", map[string]any{
			"count":            len(ids),
			"notification_ids": ids,
			"message":          msg,
		})
	}
	return deliveredCount
}

func buildMasterNotificationMessage(wfID string, items []store.MasterNotification) string {
	parts := make([]string, 0, len(items))
	for _, it := range items {
		parts = append(parts, fmt.Sprintf("[%s] %s", it.EventType, truncateOneLine(it.Summary, 100)))
	}
	return fmt.Sprintf(
		"[flowd 通知] %d 条里程碑待处理：%s。请先执行 flow wf state --ack %s 查看最新状态与产物并推进下一步。",
		len(items), strings.Join(parts, "；"), wfID,
	)
}

func (e *Engine) AttachTask(taskID, clientID string, rw io.ReadWriter, rows, cols uint16) error {
	tk, err := e.cfg.Store.GetTask(taskID)
	if err != nil {
		return err
	}
	if tk.CurrentRunID == "" {
		return fmt.Errorf("task %s has no active run to attach", taskID)
	}
	run, err := e.cfg.Store.GetRun(tk.CurrentRunID)
	if err != nil {
		return err
	}
	return e.cfg.Transport.Attach(tk.Host, run.PtyID, clientID, rw, rows, cols)
}

func (e *Engine) TailTaskPTY(taskID string, lines int) (string, error) {
	tk, err := e.cfg.Store.GetTask(taskID)
	if err != nil {
		return "", err
	}
	if tk.CurrentRunID == "" {
		return "", fmt.Errorf("task %s has no run yet", taskID)
	}
	run, err := e.cfg.Store.GetRun(tk.CurrentRunID)
	if err != nil {
		return "", err
	}
	return e.cfg.Transport.Tail(tk.Host, run.PtyID, lines)
}

func (e *Engine) ReadArtifact(artifactID, path string, maxBytes int) (string, error) {
	if maxBytes <= 0 {
		maxBytes = 64 * 1024
	}
	targetPath := path
	if artifactID != "" {
		a, err := e.cfg.Store.GetArtifact(artifactID)
		if err != nil {
			return "", err
		}
		targetPath = a.Path
	}
	if targetPath == "" {
		return "", errors.New("artifact_id or path is required")
	}
	data, err := os.ReadFile(targetPath)
	if err != nil {
		return "", err
	}
	if len(data) > maxBytes {
		return string(data[:maxBytes]) + "\n... [truncated]", nil
	}
	return string(data), nil
}

func (e *Engine) RecordDecision(wfID, content string, supersedeID int64) (store.Decision, error) {
	if strings.TrimSpace(content) == "" {
		return store.Decision{}, errors.New("decision content cannot be empty")
	}
	d, err := e.cfg.Store.AddDecision(wfID, content, supersedeID)
	if err != nil {
		return store.Decision{}, err
	}
	decs, _ := e.cfg.Store.ListActiveDecisions(wfID)
	_ = adapter.WriteDecisionsMarkdown(e.wfDataDir(wfID), decs)
	e.emit(wfID, "", "decision.recorded", map[string]any{"id": d.ID, "content": d.Content})
	return d, nil
}

func (e *Engine) StatusSummary() (protocol.StatusSummary, error) {
	hostname, _ := os.Hostname()
	wfs, err := e.cfg.Store.ListWorkflows()
	if err != nil {
		return protocol.StatusSummary{}, err
	}
	sum := protocol.StatusSummary{
		Host:      hostname,
		ViewsOpen: e.cfg.Transport.AttachedViews(),
	}
	for _, wf := range wfs {
		tasks, _ := e.cfg.Store.ListTasksByWorkflow(wf.ID)
		for _, t := range tasks {
			switch t.Status {
			case "running", "queued_lock":
				if t.Kind != "master" {
					sum.Active++
				}
			case "gate_pending", "waiting_input":
				sum.Gates++
			case "failed", "blocked":
				sum.Failed++
			}
		}
	}
	return sum, nil
}

type TaskDetail struct {
	Task     store.Task     `json:"task"`
	Workflow store.Workflow `json:"workflow"`
}

type GateItem struct {
	Task         store.Task `json:"task"`
	WorkflowName string     `json:"workflow_name"`
}

func (e *Engine) GetTaskDetail(taskID string) (TaskDetail, error) {
	tk, err := e.cfg.Store.GetTask(taskID)
	if err != nil {
		return TaskDetail{}, err
	}
	wf, err := e.cfg.Store.GetWorkflow(tk.WfID)
	if err != nil {
		return TaskDetail{}, err
	}
	return TaskDetail{Task: tk, Workflow: wf}, nil
}

func (e *Engine) ListPendingGates() ([]GateItem, error) {
	wfs, err := e.cfg.Store.ListWorkflows()
	if err != nil {
		return nil, err
	}
	var out []GateItem
	for _, wf := range wfs {
		tasks, _ := e.cfg.Store.ListTasksByWorkflow(wf.ID)
		for _, t := range tasks {
			if t.Status == "gate_pending" || t.Status == "waiting_input" {
				out = append(out, GateItem{Task: t, WorkflowName: wf.DisplayName})
			}
		}
	}
	return out, nil
}

func (e *Engine) Ping() map[string]any {
	hostname, _ := os.Hostname()
	return map[string]any{
		"host":            hostname,
		"default_workdir": e.defaultWorkdir(),
		"server_time_ms":  time.Now().UnixMilli(),
	}
}

func fileSHA256(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}
