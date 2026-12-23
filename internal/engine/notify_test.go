package engine

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hyprflow/internal/adapter"
	"hyprflow/internal/protocol"
	"hyprflow/internal/ptybroker"
	"hyprflow/internal/store"
	"hyprflow/internal/transport"
	_ "modernc.org/sqlite"
)

func newNotifyTestEngine(t *testing.T, idle, tick time.Duration) *Engine {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	cfg := adapter.DefaultConfig()
	cfg.DefaultMaster = "test_master"
	cfg.Adapters["test_master"] = adapter.Profile{
		Mode:      "interactive",
		CmdMaster: []string{"sh", "-c", "while IFS= read -r line; do echo \"RECV:$line\"; done"},
		CmdFresh:  []string{"sh", "-c", "while IFS= read -r line; do echo \"RECV:$line\"; done"},
	}
	cfg.Adapters["test_sleep"] = adapter.Profile{
		Mode:       "oneshot",
		CmdFresh:   []string{"sleep", "30"},
		CmdOneshot: []string{"sleep", "30"},
	}

	broker := ptybroker.NewBroker()
	tm := transport.NewManager(transport.NewLocalTransport(broker), transport.NewSSHTransport(filepath.Join(dir, "ssh")))
	eng := New(Config{
		Store:            st,
		Transport:        tm,
		Adapters:         cfg,
		ControlSock:      filepath.Join(dir, "control.sock"),
		CallbackSock:     filepath.Join(dir, "callback.sock"),
		StateDir:         dir,
		MasterNotifyIdle: idle,
		MasterNotifyTick: tick,
	})
	t.Cleanup(eng.Close)
	return eng
}

func TestMasterInboxLeafBranchAndIdleDelivery(t *testing.T) {
	eng := newNotifyTestEngine(t, 250*time.Millisecond, 100*time.Millisecond)
	wf, err := eng.CreateWorkflow("49438-test", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	masterTk, err := eng.EnsureMasterTask(wf.ID, "test_master")
	if err != nil {
		t.Fatalf("EnsureMasterTask: %v", err)
	}
	t.Cleanup(func() { _ = eng.ControlTask(masterTk.ID, "cancel") })

	// Plan agent stays running while MEM-4A leaf branch finishes.
	planTk, _ := eng.UpsertTask(store.Task{WfID: wf.ID, DisplayName: "Plan. MEM-5 讨论", Kind: "worker", Adapter: "test_sleep"})
	mem4Tk, _ := eng.UpsertTask(store.Task{WfID: wf.ID, DisplayName: "MEM-4A 终审", Kind: "worker", Adapter: "test_sleep"})
	t.Cleanup(func() {
		_ = eng.ControlTask(planTk.ID, "cancel")
		_ = eng.ControlTask(mem4Tk.ID, "cancel")
	})

	if _, err := eng.DispatchTask(DispatchRequest{TaskID: planTk.ID}); err != nil {
		t.Fatal(err)
	}
	run4, err := eng.DispatchTask(DispatchRequest{TaskID: mem4Tk.ID})
	if err != nil {
		t.Fatal(err)
	}

	artPath := filepath.Join(t.TempDir(), "mem4a-report.md")
	if err := os.WriteFile(artPath, []byte("# ok\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := eng.HandleReport(protocol.ReportPayload{
		Protocol:     "flow.report/v1",
		RunID:        run4.ID,
		AttemptToken: run4.AttemptToken,
		Status:       "done",
		Verdict:      "pass",
		Summary:      "MEM-4A 闭环通过",
		Artifacts:    []protocol.ReportArtifact{{Role: "report", Path: artPath}},
	}); err != nil {
		t.Fatal(err)
	}

	// Workflow must NOT be marked done while Plan Agent is still running.
	stBefore, err := eng.GetWorkflowState(wf.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	if stBefore.Workflow.Status == "done" {
		t.Fatalf("workflow should not be done while Plan agent is running")
	}
	if len(stBefore.UnreadNotifications) != 1 {
		t.Fatalf("expected 1 unread notification, got %d", len(stBefore.UnreadNotifications))
	}
	if stBefore.UnreadNotifications[0].EventType != "branch.done" {
		t.Fatalf("expected branch.done, got %s", stBefore.UnreadNotifications[0].EventType)
	}

	// Wait for idle delivery into Master PTY.
	deadline := time.Now().Add(3 * time.Second)
	delivered := false
	for time.Now().Before(deadline) {
		tail, _ := eng.TailTaskPTY(masterTk.ID, 30)
		if strings.Contains(tail, "RECV:[flowd 通知]") && strings.Contains(tail, "MEM-4A 终审") {
			delivered = true
			break
		}
		time.Sleep(80 * time.Millisecond)
	}
	if !delivered {
		tail, _ := eng.TailTaskPTY(masterTk.ID, 30)
		t.Fatalf("expected Master PTY to receive notification line, tail=%q", tail)
	}

	// Read-only state fetch (Quickshell UI) must keep delivered notifications visible.
	stRO, _ := eng.GetWorkflowStateWithOptions(wf.ID, 10, false)
	if len(stRO.UnreadNotifications) != 1 || stRO.UnreadNotifications[0].Status != "delivered" {
		t.Fatalf("expected 1 delivered unread notification, got %+v", stRO.UnreadNotifications)
	}

	// Ack state fetch (Master) returns the notification and clears inbox for subsequent reads.
	stAck, _ := eng.GetWorkflowStateWithOptions(wf.ID, 10, true)
	if len(stAck.UnreadNotifications) != 1 {
		t.Fatalf("expected ack fetch to still return unread list, got %d", len(stAck.UnreadNotifications))
	}
	stAfter, _ := eng.GetWorkflowState(wf.ID, 10)
	if len(stAfter.UnreadNotifications) != 0 {
		t.Fatalf("expected 0 unread notifications after ack, got %d", len(stAfter.UnreadNotifications))
	}
}

func TestMasterInboxFanInGateAndNoAutoSpawn(t *testing.T) {
	eng := newNotifyTestEngine(t, 150*time.Millisecond, 80*time.Millisecond)
	wf, err := eng.CreateWorkflow("fanin-gate-test", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	// No Master started yet -> notifications must stay pending without spawning Master.
	t0a, _ := eng.UpsertTask(store.Task{WfID: wf.ID, DisplayName: "0a", Kind: "worker", Adapter: "test_sleep"})
	t0b, _ := eng.UpsertTask(store.Task{WfID: wf.ID, DisplayName: "0b", Kind: "worker", Adapter: "test_sleep"})
	t0c, _ := eng.UpsertTask(store.Task{WfID: wf.ID, DisplayName: "0c Gate", Kind: "gate"})
	_ = eng.LinkTasks(wf.ID, t0a.ID, t0c.ID, "on_pass", 0)
	_ = eng.LinkTasks(wf.ID, t0b.ID, t0c.ID, "on_pass", 0)
	t.Cleanup(func() {
		_ = eng.ControlTask(t0a.ID, "cancel")
		_ = eng.ControlTask(t0b.ID, "cancel")
	})

	rA, _ := eng.DispatchTask(DispatchRequest{TaskID: t0a.ID})
	rB, _ := eng.DispatchTask(DispatchRequest{TaskID: t0b.ID})

	// 0a finishes: has outgoing edge to 0c, notify_master=false -> no premature inbox notice.
	_ = eng.HandleReport(protocol.ReportPayload{
		Protocol: "flow.report/v1", RunID: rA.ID, AttemptToken: rA.AttemptToken, Status: "done", Verdict: "pass",
	})
	stMid, _ := eng.GetWorkflowState(wf.ID, 10)
	if len(stMid.UnreadNotifications) != 0 {
		t.Fatalf("expected 0 notifications after only 0a finished, got %d", len(stMid.UnreadNotifications))
	}

	// 0b finishes -> fan-in hits 0c gate -> 1 gate.hit notification enqueued.
	_ = eng.HandleReport(protocol.ReportPayload{
		Protocol: "flow.report/v1", RunID: rB.ID, AttemptToken: rB.AttemptToken, Status: "done", Verdict: "pass",
	})
	time.Sleep(250 * time.Millisecond)

	stGate, _ := eng.GetWorkflowState(wf.ID, 10)
	if stGate.Workflow.MasterTaskID != "" {
		t.Fatalf("must not auto-spawn master when none is running")
	}
	if len(stGate.UnreadNotifications) != 1 || stGate.UnreadNotifications[0].EventType != "gate.hit" || stGate.UnreadNotifications[0].Status != "pending" {
		t.Fatalf("expected 1 pending gate.hit notification, got %+v", stGate.UnreadNotifications)
	}

	// Now user opens Master -> pending notification should be delivered once Master goes idle.
	masterTk, err := eng.EnsureMasterTask(wf.ID, "test_master")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = eng.ControlTask(masterTk.ID, "cancel") })

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		tail, _ := eng.TailTaskPTY(masterTk.ID, 30)
		if strings.Contains(tail, "RECV:[flowd 通知]") && strings.Contains(tail, "0c Gate") {
			return
		}
		time.Sleep(80 * time.Millisecond)
	}
	tail, _ := eng.TailTaskPTY(masterTk.ID, 30)
	t.Fatalf("expected newly started Master to receive pending gate.hit, tail=%q", tail)
}

func TestLegacyDatabaseMigration(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "legacy.db")
	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	// Legacy schema without notify_master column or master_inbox table.
	_, err = rawDB.Exec(`
		CREATE TABLE workflows (
			id TEXT PRIMARY KEY, display_name TEXT NOT NULL, workdir TEXT NOT NULL,
			status TEXT NOT NULL DEFAULT 'idle', master_task_id TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL
		);
		CREATE TABLE tasks (
			id TEXT PRIMARY KEY, wf_id TEXT NOT NULL, display_name TEXT NOT NULL,
			kind TEXT NOT NULL, adapter TEXT NOT NULL DEFAULT '', host TEXT NOT NULL DEFAULT 'local',
			workdir TEXT NOT NULL DEFAULT '', context_mode TEXT NOT NULL DEFAULT 'fresh',
			session_id TEXT NOT NULL DEFAULT '', locks_json TEXT NOT NULL DEFAULT '[]',
			expected_artifacts_json TEXT NOT NULL DEFAULT '[]', instruction_template TEXT NOT NULL DEFAULT '',
			timeout_sec INTEGER NOT NULL DEFAULT 1800, status TEXT NOT NULL DEFAULT 'pending',
			current_run_id TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL
		);
		INSERT INTO workflows VALUES ('wf_old', '49438', '/tmp', 'done', '', 1, 1);
		INSERT INTO tasks VALUES ('tk_old', 'wf_old', '0a', 'worker', 'agy', 'local', '', 'fresh', '', '[]', '[]', '', 1800, 'done', '', 1, 1);
	`)
	_ = rawDB.Close()
	if err != nil {
		t.Fatal(err)
	}

	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("store.Open on legacy db failed: %v", err)
	}
	defer st.Close()

	tk, err := st.GetTask("tk_old")
	if err != nil || tk.DisplayName != "0a" || tk.NotifyMaster {
		t.Fatalf("unexpected migrated task: %+v err=%v", tk, err)
	}
	n, err := st.EnqueueMasterNotification(store.MasterNotification{
		WfID: "wf_old", TaskID: "tk_old", EventType: "branch.done", Summary: "ok",
	})
	if err != nil || n.ID == 0 {
		t.Fatalf("enqueue on migrated db failed: %+v err=%v", n, err)
	}
}

func TestEnsureMasterRespawnsStaleRunAfterDaemonRestart(t *testing.T) {
	eng := newNotifyTestEngine(t, 200*time.Millisecond, 100*time.Millisecond)
	wf, err := eng.CreateWorkflow("stale-master-test", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	// Simulate a Master task & running run left in SQLite after a daemon restart (no live PTY in broker).
	staleTk, err := eng.UpsertTask(store.Task{
		WfID:        wf.ID,
		DisplayName: "Master Agent",
		Kind:        "master",
		Adapter:     "test_master",
		Host:        "local",
		Workdir:     wf.Workdir,
		Status:      "running",
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = eng.cfg.Store.SetWorkflowMasterTask(wf.ID, staleTk.ID)
	_ = eng.cfg.Store.CreateRun(store.TaskRun{
		ID:           "run_stale_1",
		WfID:         wf.ID,
		TaskID:       staleTk.ID,
		AttemptToken: "tok_stale_1",
		Status:       "running",
		PtyID:        "pty_run_stale_1",
	})
	_ = eng.cfg.Store.UpdateTaskStatus(staleTk.ID, "running", "run_stale_1")

	tk, err := eng.EnsureMasterTask(wf.ID, "")
	if err != nil {
		t.Fatalf("EnsureMasterTask failed on stale run: %v", err)
	}
	t.Cleanup(func() { _ = eng.ControlTask(tk.ID, "cancel") })

	if tk.CurrentRunID == "run_stale_1" {
		t.Fatalf("expected EnsureMasterTask to respawn a new run instead of returning stale run")
	}
	oldRun, _ := eng.cfg.Store.GetRun("run_stale_1")
	if oldRun.Status == "running" {
		t.Fatalf("expected old stale run to be finalized, got %s", oldRun.Status)
	}
	newRun, _ := eng.cfg.Store.GetRun(tk.CurrentRunID)
	if _, alive := eng.cfg.Transport.IdleDuration(tk.Host, newRun.PtyID); !alive {
		t.Fatalf("expected respawned master PTY %s to be alive", newRun.PtyID)
	}
}
