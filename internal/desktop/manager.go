package desktop

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"hyprflow/internal/ipc"
	"hyprflow/internal/store"
)

type WindowRecord struct {
	TaskID      string `json:"task_id"`
	WfID        string `json:"wf_id"`
	WfName      string `json:"wf_name"`
	TaskName    string `json:"task_name"`
	Kind        string `json:"kind"`
	Host        string `json:"host"`
	Status      string `json:"status"`
	Address     string `json:"address"`
	PID         int    `json:"pid"`
	KittySock   string `json:"kitty_sock"`
	Title       string `json:"title"`
	Workspace   string `json:"workspace"`
}

type ManagerConfig struct {
	Hyprland          *Hyprland
	Kitty             KittyController
	FlowClient        *ipc.Client
	ControlSock       string
	FlowBin           string
	RuntimeDir        string
	OrchestratorClass string
	SpecialWorkspace  string
	AutoStashDone     bool
	EnableNotify      bool
}

type taskDetailResp struct {
	Task     store.Task     `json:"task"`
	Workflow store.Workflow `json:"workflow"`
}

type gateItemResp struct {
	Task         store.Task `json:"task"`
	WorkflowName string     `json:"workflow_name"`
}

// Manager coordinates on-demand Kitty windows, Hyprland focus/borders, and hot title sync on rename.
type Manager struct {
	cfg ManagerConfig

	mu      sync.Mutex
	byTask  map[string]*WindowRecord // task_id -> open window
	byAddr  map[string]string        // normalized hyprland addr -> task_id
	pending map[string]*WindowRecord // expected initial title or pid -> record awaiting openwindow
}

func NewManager(cfg ManagerConfig) *Manager {
	if cfg.Kitty == nil {
		cfg.Kitty = NewExecKitty("kitty")
	}
	if cfg.FlowBin == "" {
		if exe, err := os.Executable(); err == nil {
			cfg.FlowBin = exe
		} else {
			cfg.FlowBin = "flow"
		}
	}
	if cfg.RuntimeDir == "" {
		home, _ := os.UserHomeDir()
		cfg.RuntimeDir = filepath.Join(home, ".cache", "flow", "kitty")
	}
	if cfg.OrchestratorClass == "" {
		cfg.OrchestratorClass = "flow-orchestrator"
	}
	if cfg.SpecialWorkspace == "" {
		cfg.SpecialWorkspace = "flow"
	}
	if cfg.FlowClient == nil {
		cfg.FlowClient = ipc.NewClient(cfg.ControlSock)
	}
	_ = os.MkdirAll(cfg.RuntimeDir, 0o700)

	return &Manager{
		cfg:     cfg,
		byTask:  make(map[string]*WindowRecord),
		byAddr:  make(map[string]string),
		pending: make(map[string]*WindowRecord),
	}
}

func (m *Manager) registryPath() string {
	return filepath.Join(m.cfg.RuntimeDir, "views.json")
}

// Reconcile synchronizes in-memory window tracking against live Hyprland clients and persisted views.json.
func (m *Manager) Reconcile() error {
	clients, err := m.cfg.Hyprland.Clients()
	if err != nil {
		return err
	}
	liveByAddr := make(map[string]HyprClient, len(clients))
	liveByPID := make(map[int]HyprClient, len(clients))
	for _, c := range clients {
		norm := NormalizeAddr(c.Address)
		if norm != "" {
			liveByAddr[norm] = c
		}
		if c.PID > 0 {
			liveByPID[c.PID] = c
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	// Load previously saved records so one-shot CLI calls (`flow open`) & restarts share state.
	if raw, rerr := os.ReadFile(m.registryPath()); rerr == nil {
		var saved []*WindowRecord
		if json.Unmarshal(raw, &saved) == nil {
			for _, rec := range saved {
				if _, exists := m.byTask[rec.TaskID]; !exists {
					m.byTask[rec.TaskID] = rec
					if rec.Address != "" {
						m.byAddr[NormalizeAddr(rec.Address)] = rec.TaskID
					}
				}
			}
		}
	}

	// Prune closed windows and refresh live addresses/workspaces.
	for taskID, rec := range m.byTask {
		norm := NormalizeAddr(rec.Address)
		if c, ok := liveByAddr[norm]; ok {
			rec.Address = norm
			rec.Workspace = c.Workspace.Name
			rec.Title = c.Title
			m.byAddr[norm] = taskID
			continue
		}
		if rec.PID > 0 {
			if c, ok := liveByPID[rec.PID]; ok {
				newAddr := NormalizeAddr(c.Address)
				delete(m.byAddr, norm)
				rec.Address = newAddr
				rec.Workspace = c.Workspace.Name
				rec.Title = c.Title
				m.byAddr[newAddr] = taskID
				continue
			}
		}
		// Window no longer exists in Hyprland -> clean up.
		delete(m.byAddr, norm)
		delete(m.byTask, taskID)
		if rec.KittySock != "" && (rec.PID <= 0 || syscall.Kill(rec.PID, 0) != nil) {
			_ = os.Remove(rec.KittySock)
		}
	}

	m.persistLocked()
	return nil
}

func (m *Manager) persistLocked() {
	list := make([]*WindowRecord, 0, len(m.byTask))
	for _, r := range m.byTask {
		list = append(list, r)
	}
	raw, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return
	}
	tmp := m.registryPath() + ".tmp"
	if os.WriteFile(tmp, raw, 0o600) == nil {
		_ = os.Rename(tmp, m.registryPath())
	}
}

func (m *Manager) ListViews() []WindowRecord {
	_ = m.Reconcile()
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]WindowRecord, 0, len(m.byTask))
	for _, r := range m.byTask {
		out = append(out, *r)
	}
	return out
}

// OpenOrFocusTask focuses an already-open Kitty window for taskID, or spawns a new one on demand.
func (m *Manager) OpenOrFocusTask(taskID string) (WindowRecord, error) {
	_ = m.Reconcile()

	m.mu.Lock()
	existing, ok := m.byTask[taskID]
	m.mu.Unlock()

	if ok && existing.Address != "" {
		if err := m.cfg.Hyprland.FocusWindow(existing.Address); err == nil {
			return *existing, nil
		}
		// Stale address; re-reconcile and fall through to spawn.
		_ = m.Reconcile()
	}

	var detail taskDetailResp
	if err := m.cfg.FlowClient.Call("task.get", map[string]any{"task_id": taskID}, &detail); err != nil {
		return WindowRecord{}, fmt.Errorf("fetch task %s: %w", taskID, err)
	}
	if detail.Task.Kind == "gate" {
		return WindowRecord{}, fmt.Errorf("gate node %q has no terminal session; use [A] Approve or [X] Reject", detail.Task.DisplayName)
	}
	// If a worker task has never been dispatched yet, auto-dispatch it so attaching enters a live PTY immediately.
	if detail.Task.CurrentRunID == "" {
		var run store.TaskRun
		if err := m.cfg.FlowClient.Call("task.dispatch", map[string]any{"task_id": taskID}, &run); err != nil {
			return WindowRecord{}, fmt.Errorf("auto-dispatch task %s: %w", taskID, err)
		}
		if run.Status == "queued_lock" || run.ID == "" {
			return WindowRecord{}, fmt.Errorf("task %q is queued waiting for mutex lock", detail.Task.DisplayName)
		}
		if err := m.cfg.FlowClient.Call("task.get", map[string]any{"task_id": taskID}, &detail); err != nil {
			return WindowRecord{}, fmt.Errorf("refetch task %s: %w", taskID, err)
		}
	}

	return m.spawnForTask(detail.Workflow, detail.Task, "", "")
}

// OpenOrFocusMaster lazily spawns the workflow's Master Agent (via flowd) and opens/focuses its golden Kitty window.
func (m *Manager) OpenOrFocusMaster(wfID, adapterOverride string) (WindowRecord, error) {
	var tk store.Task
	if err := m.cfg.FlowClient.Call("master.ensure", map[string]any{
		"wf_id":   wfID,
		"adapter": adapterOverride,
	}, &tk); err != nil {
		return WindowRecord{}, fmt.Errorf("ensure master agent for %s: %w", wfID, err)
	}

	_ = m.Reconcile()
	m.mu.Lock()
	existing, ok := m.byTask[tk.ID]
	m.mu.Unlock()

	if ok && existing.Address != "" {
		if err := m.cfg.Hyprland.FocusWindow(existing.Address); err == nil {
			return *existing, nil
		}
	}

	var detail taskDetailResp
	if err := m.cfg.FlowClient.Call("task.get", map[string]any{"task_id": tk.ID}, &detail); err != nil {
		return WindowRecord{}, fmt.Errorf("fetch master task %s: %w", tk.ID, err)
	}

	return m.spawnForTask(detail.Workflow, detail.Task, wfID, adapterOverride)
}

func (m *Manager) spawnForTask(wf store.Workflow, tk store.Task, masterWfID, adapterOverride string) (WindowRecord, error) {
	title := FormatWindowTitle(wf.DisplayName, tk.DisplayName, tk.Kind, tk.Host)
	class := WindowClass(tk.Kind)
	kittySock := KittySockPath(m.cfg.RuntimeDir, tk.ID)

	rec := &WindowRecord{
		TaskID:    tk.ID,
		WfID:      wf.ID,
		WfName:    wf.DisplayName,
		TaskName:  tk.DisplayName,
		Kind:      tk.Kind,
		Host:      tk.Host,
		Status:    tk.Status,
		KittySock: kittySock,
		Title:     title,
	}

	m.mu.Lock()
	m.pending[title] = rec
	m.mu.Unlock()

	pid, err := m.cfg.Kitty.Spawn(KittySpawnSpec{
		FlowBin:     m.cfg.FlowBin,
		ControlSock: m.cfg.ControlSock,
		KittySock:   kittySock,
		Class:       class,
		Title:       title,
		TaskID:      tk.ID,
		MasterWfID:  masterWfID,
		Adapter:     adapterOverride,
	})
	if err != nil {
		m.mu.Lock()
		delete(m.pending, title)
		m.mu.Unlock()
		return WindowRecord{}, err
	}
	rec.PID = pid

	// Resolve Hyprland window address (wait briefly for Wayland window map)
	addr, ws := m.waitForWindowAddress(pid, class, title, 2500*time.Millisecond)
	rec.Address = addr
	rec.Workspace = ws

	m.mu.Lock()
	delete(m.pending, title)
	m.byTask[tk.ID] = rec
	if addr != "" {
		m.byAddr[addr] = tk.ID
	}
	m.persistLocked()
	m.mu.Unlock()

	// Apply semantic Catppuccin status border immediately
	if addr != "" {
		activeHex, inactiveHex := StatusBorderColor(tk.Kind, tk.Host, tk.Status)
		_ = m.cfg.Hyprland.SetBorderColor(addr, activeHex, inactiveHex)
	}
	return *rec, nil
}

func (m *Manager) waitForWindowAddress(pid int, class, title string, maxWait time.Duration) (string, string) {
	deadline := time.Now().Add(maxWait)
	for {
		if clients, err := m.cfg.Hyprland.Clients(); err == nil {
			for _, c := range clients {
				if pid > 0 && c.PID == pid {
					return NormalizeAddr(c.Address), c.Workspace.Name
				}
			}
			for _, c := range clients {
				if c.Class == class && (c.InitialTitle == title || c.Title == title) {
					return NormalizeAddr(c.Address), c.Workspace.Name
				}
			}
		}
		if time.Now().After(deadline) {
			return "", ""
		}
		time.Sleep(60 * time.Millisecond)
	}
}

// CloseView cleanly closes a single Agent Kitty window (Detach only; backend Raw PTY stays alive).
func (m *Manager) CloseView(taskID string) error {
	_ = m.Reconcile()
	m.mu.Lock()
	rec, ok := m.byTask[taskID]
	if ok {
		delete(m.byTask, taskID)
		if rec.Address != "" {
			delete(m.byAddr, rec.Address)
		}
		m.persistLocked()
	}
	m.mu.Unlock()

	if !ok {
		return nil
	}
	if rec.Address != "" {
		_ = m.cfg.Hyprland.CloseWindow(rec.Address)
	}
	if rec.KittySock != "" {
		_ = os.Remove(rec.KittySock)
	}
	return nil
}

// CloseAllViews detaches all open Kitty windows (optionally filtered to a single workflow).
func (m *Manager) CloseAllViews(wfID string) (int, error) {
	_ = m.Reconcile()
	m.mu.Lock()
	var targets []*WindowRecord
	for tid, rec := range m.byTask {
		if wfID != "" && rec.WfID != wfID {
			continue
		}
		targets = append(targets, rec)
		delete(m.byTask, tid)
		if rec.Address != "" {
			delete(m.byAddr, rec.Address)
		}
	}
	m.persistLocked()
	m.mu.Unlock()

	for _, rec := range targets {
		if rec.Address != "" {
			_ = m.cfg.Hyprland.CloseWindow(rec.Address)
		}
		if rec.KittySock != "" {
			_ = os.Remove(rec.KittySock)
		}
	}
	return len(targets), nil
}

// JumpToGate focuses the first task awaiting human approval (Super+Shift+A).
func (m *Manager) JumpToGate() (string, error) {
	var gates []gateItemResp
	if err := m.cfg.FlowClient.Call("workflow.gates", nil, &gates); err != nil {
		return "", err
	}
	if len(gates) == 0 {
		return "", errors.New("no tasks currently waiting at a gate")
	}
	g := gates[0]
	// If it's a worker node with an active PTY (e.g. need_human / loop circuit breaker), open its Kitty.
	if g.Task.Kind != "gate" && g.Task.CurrentRunID != "" {
		rec, err := m.OpenOrFocusTask(g.Task.ID)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("focused gate task %s (%s) at %s", g.Task.DisplayName, g.WorkflowName, rec.Address), nil
	}
	// Pure Gate node without PTY -> focus the orchestrator radar window.
	if err := m.FocusOrchestrator(); err != nil {
		return "", fmt.Errorf("gate %s (%s) requires approval in orchestrator: %w", g.Task.DisplayName, g.WorkflowName, err)
	}
	return fmt.Sprintf("focused orchestrator for gate %s (%s)", g.Task.DisplayName, g.WorkflowName), nil
}

func (m *Manager) isOrchestratorClient(c HyprClient) bool {
	if c.Class == m.cfg.OrchestratorClass || c.InitialClass == m.cfg.OrchestratorClass {
		return true
	}
	cls := strings.ToLower(c.Class)
	initCls := strings.ToLower(c.InitialClass)
	if cls == "org.quickshell" || cls == "quickshell" || initCls == "org.quickshell" || initCls == "quickshell" {
		if strings.HasPrefix(strings.ToLower(c.Title), "hyprflow") || strings.HasPrefix(strings.ToLower(c.InitialTitle), "hyprflow") {
			return true
		}
	}
	return false
}

// FocusOrchestrator brings the xdg-toplevel orchestrator window to the current workspace and focuses it.
func (m *Manager) FocusOrchestrator() error {
	clients, err := m.cfg.Hyprland.Clients()
	if err != nil {
		return err
	}
	for _, c := range clients {
		if m.isOrchestratorClient(c) {
			ws, werr := m.cfg.Hyprland.ActiveWorkspace()
			if werr == nil && c.Workspace.ID != ws.ID {
				_ = m.cfg.Hyprland.MoveToWorkspace(c.Address, FormatWorkspaceID(ws.ID))
			}
			return m.cfg.Hyprland.FocusWindow(c.Address)
		}
	}
	return fmt.Errorf("orchestrator window (class=%s or quickshell title=hyprflow*) is not open", m.cfg.OrchestratorClass)
}

// ToggleOrchestrator implements Win+Tab: brings orchestrator to current workspace, or stashes to special:flow if already focused.
func (m *Manager) ToggleOrchestrator() (string, error) {
	clients, err := m.cfg.Hyprland.Clients()
	if err != nil {
		return "", err
	}
	var orch *HyprClient
	for i := range clients {
		if m.isOrchestratorClient(clients[i]) {
			orch = &clients[i]
			break
		}
	}
	if orch == nil {
		return "not_running", nil
	}

	activeWin, _ := m.cfg.Hyprland.ActiveWindow()
	activeWS, err := m.cfg.Hyprland.ActiveWorkspace()
	if err != nil {
		return "", err
	}

	orchAddr := NormalizeAddr(orch.Address)
	// If orchestrator is currently focused in the active workspace -> hide it to special:flow
	if NormalizeAddr(activeWin.Address) == orchAddr && orch.Workspace.ID == activeWS.ID {
		if err := m.cfg.Hyprland.MoveToWorkspaceSilent(orchAddr, "special:"+m.cfg.SpecialWorkspace); err != nil {
			return "", err
		}
		return "hidden", nil
	}

	// Otherwise bring it into current workspace and focus it
	if orch.Workspace.ID != activeWS.ID {
		if err := m.cfg.Hyprland.MoveToWorkspace(orchAddr, FormatWorkspaceID(activeWS.ID)); err != nil {
			return "", err
		}
	}
	if err := m.cfg.Hyprland.FocusWindow(orchAddr); err != nil {
		return "", err
	}
	_ = m.cfg.Hyprland.SetBorderColor(orchAddr, ColorLavender, "585b70")
	return "shown", nil
}

// Watch runs the live dual-stream synchronization loop (flowd events + Hyprland .socket2.sock).
func (m *Manager) Watch(ctx context.Context) error {
	_ = m.Reconcile()
	errCh := make(chan error, 2)

	// 1. Hyprland window lifecycle watcher
	go func() {
		errCh <- m.cfg.Hyprland.WatchEvents(ctx, func(ev HyprEvent) {
			m.handleHyprEvent(ev)
		})
	}()

	// 2. flowd event bus watcher (with auto-reconnect for SSH tunnels)
	go func() {
		var lastSeq int64 = -1
		for {
			if ctx.Err() != nil {
				errCh <- ctx.Err()
				return
			}
			conn, err := m.cfg.FlowClient.OpenSubscribe("*", lastSeq)
			if err != nil {
				select {
				case <-ctx.Done():
					errCh <- ctx.Err()
					return
				case <-time.After(1 * time.Second):
					continue
				}
			}
			go func() {
				<-ctx.Done()
				_ = conn.Close()
			}()
			sc := bufio.NewScanner(conn)
			sc.Buffer(make([]byte, 16*1024), 1024*1024)
			for sc.Scan() {
				var ev store.Event
				if json.Unmarshal(sc.Bytes(), &ev) == nil {
					if ev.Seq > lastSeq {
						lastSeq = ev.Seq
					}
					m.handleFlowEvent(ev)
				}
			}
			_ = conn.Close()
			if ctx.Err() != nil {
				errCh <- ctx.Err()
				return
			}
			time.Sleep(1 * time.Second)
		}
	}()

	return <-errCh
}

func (m *Manager) handleHyprEvent(ev HyprEvent) {
	switch ev.Name {
	case "closewindow":
		addr := NormalizeAddr(ev.Data)
		m.mu.Lock()
		if tid, ok := m.byAddr[addr]; ok {
			if rec, rok := m.byTask[tid]; rok && rec.KittySock != "" {
				_ = os.Remove(rec.KittySock)
			}
			delete(m.byAddr, addr)
			delete(m.byTask, tid)
			m.persistLocked()
		}
		m.mu.Unlock()

	case "openwindow":
		addr, ws, _, title, ok := ParseOpenWindow(ev.Data)
		if !ok {
			return
		}
		m.mu.Lock()
		rec, exists := m.pending[title]
		if exists {
			delete(m.pending, title)
			rec.Address = addr
			rec.Workspace = ws
			m.byTask[rec.TaskID] = rec
			m.byAddr[addr] = rec.TaskID
			m.persistLocked()
		}
		m.mu.Unlock()

		if exists {
			activeHex, inactiveHex := StatusBorderColor(rec.Kind, rec.Host, rec.Status)
			_ = m.cfg.Hyprland.SetBorderColor(addr, activeHex, inactiveHex)
		}
	}
}

func (m *Manager) handleFlowEvent(ev store.Event) {
	switch ev.EventType {
	case "rename":
		var p struct {
			TargetType  string `json:"target_type"`
			TargetID    string `json:"target_id"`
			DisplayName string `json:"display_name"`
		}
		if json.Unmarshal(ev.PayloadJSON, &p) != nil {
			return
		}
		m.applyRename(p.TargetType, p.TargetID, p.DisplayName)

	case "master.inbox":
		if !m.cfg.EnableNotify {
			return
		}
		var p struct {
			EventType string `json:"event_type"`
			Summary   string `json:"summary"`
		}
		if json.Unmarshal(ev.PayloadJSON, &p) != nil {
			return
		}
		// gate.hit and task.failed/blocked already emit notifications via applyTaskStateUpdate.
		if p.EventType == "branch.done" || p.EventType == "task.notify" {
			msg := fmt.Sprintf("[DONE] %s", p.Summary)
			m.sendNotification(5, ColorGreen, msg)
		}

	case "task.status", "handoff", "gate.hit", "gate.resolved", "master.started":
		if ev.TaskID == "" {
			return
		}
		var detail taskDetailResp
		if err := m.cfg.FlowClient.Call("task.get", map[string]any{"task_id": ev.TaskID}, &detail); err != nil {
			return
		}
		var statusPayload struct {
			Status string `json:"status"`
		}
		_ = json.Unmarshal(ev.PayloadJSON, &statusPayload)
		m.applyTaskStateUpdate(detail.Workflow, detail.Task, ev.EventType, statusPayload.Status)
	}
}

func (m *Manager) applyRename(targetType, targetID, newName string) {
	m.mu.Lock()
	var affected []*WindowRecord
	for _, rec := range m.byTask {
		if targetType == "workflow" && rec.WfID == targetID {
			rec.WfName = newName
			rec.Title = FormatWindowTitle(rec.WfName, rec.TaskName, rec.Kind, rec.Host)
			cp := *rec
			affected = append(affected, &cp)
		} else if targetType == "task" && rec.TaskID == targetID {
			rec.TaskName = newName
			rec.Title = FormatWindowTitle(rec.WfName, rec.TaskName, rec.Kind, rec.Host)
			cp := *rec
			affected = append(affected, &cp)
		}
	}
	if len(affected) > 0 {
		m.persistLocked()
	}
	m.mu.Unlock()

	for _, rec := range affected {
		_ = m.cfg.Kitty.SetWindowTitle(rec.KittySock, rec.Title)
	}
}

func (m *Manager) applyTaskStateUpdate(wf store.Workflow, tk store.Task, eventType, eventStatus string) {
	m.mu.Lock()
	rec, isOpen := m.byTask[tk.ID]
	var addr string
	if isOpen {
		rec.Status = tk.Status
		rec.WfName = wf.DisplayName
		rec.TaskName = tk.DisplayName
		addr = rec.Address
		m.persistLocked()
	}
	m.mu.Unlock()

	if isOpen && addr != "" {
		activeHex, inactiveHex := StatusBorderColor(tk.Kind, tk.Host, tk.Status)
		_ = m.cfg.Hyprland.SetBorderColor(addr, activeHex, inactiveHex)

		if m.cfg.AutoStashDone && tk.Status == "done" && tk.Kind == "worker" {
			_ = m.cfg.Hyprland.MoveToWorkspaceSilent(addr, "special:flow-done")
		}
	}

	if m.cfg.EnableNotify {
		switch {
		case eventType == "gate.hit" && (tk.Status == "gate_pending" || tk.Status == "waiting_input"):
			msg := fmt.Sprintf("[GATE] %s / %s awaiting approval", wf.DisplayName, tk.DisplayName)
			m.sendNotification(0, ColorAmber, msg)
		case eventType == "task.status" && (eventStatus == "failed" || eventStatus == "blocked"):
			msg := fmt.Sprintf("[FAILED] %s / %s (%s)", wf.DisplayName, tk.DisplayName, eventStatus)
			m.sendNotification(3, ColorRed, msg)
		}
	}
}

func (m *Manager) sendNotification(hyprIcon int, hexColor, message string) {
	if err := m.cfg.Hyprland.Notify(hyprIcon, 6000, hexColor, message); err == nil {
		return
	}
	if path, err := exec.LookPath("notify-send"); err == nil {
		_ = exec.Command(path, "hyprflow", message).Start()
	}
}
