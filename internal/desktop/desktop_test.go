package desktop

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"hyprflow/internal/adapter"
	"hyprflow/internal/engine"
	"hyprflow/internal/ipc"
	"hyprflow/internal/ptybroker"
	"hyprflow/internal/store"
	"hyprflow/internal/transport"
)

type fakeHyprlandServer struct {
	cmdSock   string
	eventSock string
	cmdLn     net.Listener
	evLn      net.Listener

	mu         sync.Mutex
	clients    []HyprClient
	activeWin  HyprClient
	activeWS   ActiveWorkspace
	dispatches []string
	evConns    []net.Conn
}

func startFakeHyprland(t *testing.T, dir string) *fakeHyprlandServer {
	t.Helper()
	fs := &fakeHyprlandServer{
		cmdSock:   filepath.Join(dir, ".socket.sock"),
		eventSock: filepath.Join(dir, ".socket2.sock"),
		activeWS:  ActiveWorkspace{ID: 1, Name: "1", Monitor: "DP-1"},
	}
	var err error
	fs.cmdLn, err = net.Listen("unix", fs.cmdSock)
	if err != nil {
		t.Fatal(err)
	}
	fs.evLn, err = net.Listen("unix", fs.eventSock)
	if err != nil {
		t.Fatal(err)
	}

	go func() {
		for {
			conn, err := fs.cmdLn.Accept()
			if err != nil {
				return
			}
			go fs.handleCmd(conn)
		}
	}()
	go func() {
		for {
			conn, err := fs.evLn.Accept()
			if err != nil {
				return
			}
			fs.mu.Lock()
			fs.evConns = append(fs.evConns, conn)
			fs.mu.Unlock()
		}
	}()

	t.Cleanup(func() {
		_ = fs.cmdLn.Close()
		_ = fs.evLn.Close()
		fs.mu.Lock()
		for _, c := range fs.evConns {
			_ = c.Close()
		}
		fs.mu.Unlock()
	})
	return fs
}

func (f *fakeHyprlandServer) handleCmd(conn net.Conn) {
	defer conn.Close()
	buf := make([]byte, 4096)
	n, err := conn.Read(buf)
	if err != nil || n == 0 {
		return
	}
	cmd := strings.TrimSpace(string(buf[:n]))

	f.mu.Lock()
	defer f.mu.Unlock()

	switch {
	case cmd == "j/clients":
		raw, _ := json.Marshal(f.clients)
		_, _ = conn.Write(raw)
	case cmd == "j/activewindow":
		raw, _ := json.Marshal(f.activeWin)
		_, _ = conn.Write(raw)
	case cmd == "j/activeworkspace":
		raw, _ := json.Marshal(f.activeWS)
		_, _ = conn.Write(raw)
	case strings.HasPrefix(cmd, "dispatch "):
		f.dispatches = append(f.dispatches, cmd)
		_, _ = io.WriteString(conn, "ok")
	default:
		f.dispatches = append(f.dispatches, cmd)
		_, _ = io.WriteString(conn, "ok")
	}
}

func (f *fakeHyprlandServer) emitEvent(line string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.evConns {
		_, _ = io.WriteString(c, line+"\n")
	}
}

func (f *fakeHyprlandServer) addClient(c HyprClient) {
	f.mu.Lock()
	f.clients = append(f.clients, c)
	f.mu.Unlock()
}

func (f *fakeHyprlandServer) getDispatches() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := make([]string, len(f.dispatches))
	copy(cp, f.dispatches)
	return cp
}

type fakeKitty struct {
	mu          sync.Mutex
	spawned     []KittySpawnSpec
	titleChange map[string]string
	hypr        *fakeHyprlandServer
	nextPID     int
}

func (k *fakeKitty) Spawn(spec KittySpawnSpec) (int, error) {
	k.mu.Lock()
	k.nextPID++
	pid := 40000 + k.nextPID
	addr := "0xdeadbeef0" + string(rune('0'+k.nextPID))
	k.spawned = append(k.spawned, spec)
	k.mu.Unlock()

	k.hypr.addClient(HyprClient{
		Address:      addr,
		PID:          pid,
		Class:        spec.Class,
		InitialClass: spec.Class,
		Title:        spec.Title,
		InitialTitle: spec.Title,
		Workspace:    WorkspaceRef{ID: 1, Name: "1"},
	})
	return pid, nil
}

func (k *fakeKitty) SetWindowTitle(kittySock, title string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.titleChange == nil {
		k.titleChange = map[string]string{}
	}
	k.titleChange[kittySock] = title
	return nil
}

func TestDesktopOpenFocusRenameAndClose(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	adCfg := adapter.DefaultConfig()
	adCfg.Adapters["test_sleep"] = adapter.Profile{
		Mode:       "interactive",
		CmdFresh:   []string{"sleep", "30"},
		CmdOneshot: []string{"sleep", "30"},
	}

	ctrlSock := filepath.Join(dir, "control.sock")
	cbSock := filepath.Join(dir, "callback.sock")
	broker := ptybroker.NewBroker()
	tm := transport.NewManager(transport.NewLocalTransport(broker), transport.NewSSHTransport(filepath.Join(dir, "ssh")))
	eng := engine.New(engine.Config{
		Store:        st,
		Transport:    tm,
		Adapters:     adCfg,
		ControlSock:  ctrlSock,
		CallbackSock: cbSock,
		StateDir:     dir,
	})
	srv := ipc.NewServer(eng, ctrlSock, cbSock)
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	wf, err := eng.CreateWorkflow("auth-refactor", dir)
	if err != nil {
		t.Fatal(err)
	}
	tk, err := eng.UpsertTask(store.Task{
		WfID:        wf.ID,
		DisplayName: "Backend Agent",
		Kind:        "worker",
		Adapter:     "test_sleep",
		Host:        "local",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.DispatchTask(engine.DispatchRequest{TaskID: tk.ID}); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = eng.ControlTask(tk.ID, "cancel") }()

	hyprSrv := startFakeHyprland(t, dir)
	fk := &fakeKitty{hypr: hyprSrv}
	mgr := NewManager(ManagerConfig{
		Hyprland:    NewHyprland(hyprSrv.cmdSock, hyprSrv.eventSock),
		Kitty:       fk,
		ControlSock: ctrlSock,
		RuntimeDir:  filepath.Join(dir, "runtime"),
	})

	// 1. First OpenOrFocusTask spawns Kitty and applies Cyan border color
	rec1, err := mgr.OpenOrFocusTask(tk.ID)
	if err != nil {
		t.Fatalf("first OpenOrFocusTask failed: %v", err)
	}
	if rec1.Address == "" || rec1.Title != "[auth-refactor] [LOCAL] Backend Agent" {
		t.Fatalf("unexpected window record: %+v", rec1)
	}

	// 2. Second OpenOrFocusTask must FOCUS existing window instead of spawning a duplicate
	rec2, err := mgr.OpenOrFocusTask(tk.ID)
	if err != nil {
		t.Fatalf("second OpenOrFocusTask failed: %v", err)
	}
	if rec2.Address != rec1.Address {
		t.Fatalf("expected same address %s, got %s", rec1.Address, rec2.Address)
	}
	if len(fk.spawned) != 1 {
		t.Fatalf("expected 1 Kitty spawn, got %d", len(fk.spawned))
	}

	// Verify cyan border color & focuswindow were dispatched to Hyprland
	dispatches := strings.Join(hyprSrv.getDispatches(), "\n")
	if !strings.Contains(dispatches, "activebordercolor rgb("+ColorCyan+")") {
		t.Fatalf("expected cyan border color dispatch, got:\n%s", dispatches)
	}
	if !strings.Contains(dispatches, "dispatch focuswindow address:"+rec1.Address) {
		t.Fatalf("expected focuswindow dispatch, got:\n%s", dispatches)
	}

	// 3. Hot rename workflow & task -> verify Kitty remote title update without respawn
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = mgr.Watch(ctx) }()
	time.Sleep(150 * time.Millisecond)

	if err := eng.RenameWorkflow(wf.ID, "auth-v2"); err != nil {
		t.Fatal(err)
	}
	if err := eng.RenameTask(tk.ID, "JWT Worker"); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		fk.mu.Lock()
		got := fk.titleChange[rec1.KittySock]
		fk.mu.Unlock()
		if got == "[auth-v2] [LOCAL] JWT Worker" {
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	fk.mu.Lock()
	gotTitle := fk.titleChange[rec1.KittySock]
	fk.mu.Unlock()
	if gotTitle != "[auth-v2] [LOCAL] JWT Worker" {
		t.Fatalf("expected hot-updated Kitty title '[auth-v2] [LOCAL] JWT Worker', got %q", gotTitle)
	}

	// 4. CloseAllViews dispatches closewindow and clears registry
	closed, err := mgr.CloseAllViews(wf.ID)
	if err != nil || closed != 1 {
		t.Fatalf("expected 1 closed view, got closed=%d err=%v", closed, err)
	}
	if len(mgr.ListViews()) != 0 {
		t.Fatalf("expected 0 remaining views")
	}
}

func TestToggleOrchestratorWinTab(t *testing.T) {
	dir := t.TempDir()
	hyprSrv := startFakeHyprland(t, dir)
	orch := HyprClient{
		Address:      "0xabc123",
		Class:        "flow-orchestrator",
		InitialClass: "flow-orchestrator",
		Workspace:    WorkspaceRef{ID: -99, Name: "special:flow"},
	}
	hyprSrv.addClient(orch)

	mgr := NewManager(ManagerConfig{
		Hyprland:          NewHyprland(hyprSrv.cmdSock, hyprSrv.eventSock),
		RuntimeDir:        dir,
		OrchestratorClass: "flow-orchestrator",
		SpecialWorkspace:  "flow",
	})

	// Hidden in special:flow -> Toggle brings to workspace 1 and focuses
	state, err := mgr.ToggleOrchestrator()
	if err != nil || state != "shown" {
		t.Fatalf("expected shown, got state=%q err=%v", state, err)
	}

	// Now simulate orchestrator active in workspace 1 -> Toggle hides back to special:flow
	hyprSrv.mu.Lock()
	hyprSrv.clients[0].Workspace = WorkspaceRef{ID: 1, Name: "1"}
	hyprSrv.activeWin = hyprSrv.clients[0]
	hyprSrv.mu.Unlock()

	state, err = mgr.ToggleOrchestrator()
	if err != nil || state != "hidden" {
		t.Fatalf("expected hidden, got state=%q err=%v", state, err)
	}
	dispatches := strings.Join(hyprSrv.getDispatches(), "\n")
	if !strings.Contains(dispatches, "movetoworkspacesilent special:flow,address:0xabc123") {
		t.Fatalf("expected movetoworkspacesilent to special:flow, got:\n%s", dispatches)
	}
}

func TestToggleQuickshellFloatingWindow(t *testing.T) {
	dir := t.TempDir()
	hyprSrv := startFakeHyprland(t, dir)
	hyprSrv.addClient(HyprClient{
		Address:      "0xfeed01",
		Class:        "org.quickshell",
		InitialClass: "org.quickshell",
		Title:        "hyprflow — auth-refactor",
		InitialTitle: "hyprflow",
		Workspace:    WorkspaceRef{ID: -99, Name: "special:flow"},
	})

	mgr := NewManager(ManagerConfig{
		Hyprland:         NewHyprland(hyprSrv.cmdSock, hyprSrv.eventSock),
		RuntimeDir:       dir,
		SpecialWorkspace: "flow",
	})

	state, err := mgr.ToggleOrchestrator()
	if err != nil || state != "shown" {
		t.Fatalf("expected shown for org.quickshell hyprflow window, got state=%q err=%v", state, err)
	}
}

func TestOpenOrFocusPendingAutoDispatchAndGateReject(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	adCfg := adapter.DefaultConfig()
	adCfg.Adapters["test_sleep"] = adapter.Profile{
		Mode:       "interactive",
		CmdFresh:   []string{"sleep", "30"},
		CmdOneshot: []string{"sleep", "30"},
	}

	ctrlSock := filepath.Join(dir, "control.sock")
	cbSock := filepath.Join(dir, "callback.sock")
	broker := ptybroker.NewBroker()
	tm := transport.NewManager(transport.NewLocalTransport(broker), transport.NewSSHTransport(filepath.Join(dir, "ssh")))
	eng := engine.New(engine.Config{
		Store:        st,
		Transport:    tm,
		Adapters:     adCfg,
		ControlSock:  ctrlSock,
		CallbackSock: cbSock,
		StateDir:     dir,
	})
	srv := ipc.NewServer(eng, ctrlSock, cbSock)
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	wf, _ := eng.CreateWorkflow("auto-dispatch-test", dir)
	worker, _ := eng.UpsertTask(store.Task{
		WfID:        wf.ID,
		DisplayName: "Pending Worker",
		Kind:        "worker",
		Adapter:     "test_sleep",
		Host:        "local",
	})
	gate, _ := eng.UpsertTask(store.Task{
		WfID:        wf.ID,
		DisplayName: "Approval Gate",
		Kind:        "gate",
		Host:        "local",
	})
	defer func() { _ = eng.ControlTask(worker.ID, "cancel") }()

	hyprSrv := startFakeHyprland(t, dir)
	fk := &fakeKitty{hypr: hyprSrv}
	mgr := NewManager(ManagerConfig{
		Hyprland:    NewHyprland(hyprSrv.cmdSock, hyprSrv.eventSock),
		Kitty:       fk,
		ControlSock: ctrlSock,
		RuntimeDir:  filepath.Join(dir, "runtime"),
	})

	// Opening a gate node must return a clear error and NOT spawn Kitty
	if _, err := mgr.OpenOrFocusTask(gate.ID); err == nil {
		t.Fatal("expected error opening gate node")
	}
	if len(fk.spawned) != 0 {
		t.Fatalf("expected 0 spawns for gate node, got %d", len(fk.spawned))
	}

	// Opening a pending worker must auto-dispatch it first and then spawn Kitty
	rec, err := mgr.OpenOrFocusTask(worker.ID)
	if err != nil {
		t.Fatalf("expected pending worker auto-dispatch + open to succeed, got: %v", err)
	}
	if rec.Status != "running" || len(fk.spawned) != 1 {
		t.Fatalf("unexpected auto-dispatched record: %+v (spawns=%d)", rec, len(fk.spawned))
	}
}
