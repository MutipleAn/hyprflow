package engine

import (
	"os"
	"path/filepath"
	"testing"

	"hyprflow/internal/adapter"
	"hyprflow/internal/protocol"
	"hyprflow/internal/ptybroker"
	"hyprflow/internal/store"
	"hyprflow/internal/transport"
)

func newTestEngine(t *testing.T) *Engine {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	cfg := adapter.DefaultConfig()
	// Fast no-op adapter that stays alive briefly so tests can drive HandleReport deterministically.
	cfg.Adapters["test_sleep"] = adapter.Profile{
		Mode:       "oneshot",
		CmdFresh:   []string{"sleep", "30"},
		CmdOneshot: []string{"sleep", "30"},
	}

	broker := ptybroker.NewBroker()
	tm := transport.NewManager(transport.NewLocalTransport(broker), transport.NewSSHTransport(filepath.Join(dir, "ssh")))
	eng := New(Config{
		Store:        st,
		Transport:    tm,
		Adapters:     cfg,
		ControlSock:  filepath.Join(dir, "control.sock"),
		CallbackSock: filepath.Join(dir, "callback.sock"),
		StateDir:     dir,
	})
	t.Cleanup(eng.Close)
	return eng
}

func TestLoopCircuitBreakerAndFencing(t *testing.T) {
	eng := newTestEngine(t)
	wf, err := eng.CreateWorkflow("loop-test", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	a, _ := eng.UpsertTask(store.Task{WfID: wf.ID, DisplayName: "Coder", Kind: "worker", Adapter: "test_sleep", ContextMode: "resume"})
	b, _ := eng.UpsertTask(store.Task{WfID: wf.ID, DisplayName: "Tester", Kind: "worker", Adapter: "test_sleep", ContextMode: "fresh"})

	if err := eng.LinkTasks(wf.ID, a.ID, b.ID, "on_pass", 0); err != nil {
		t.Fatal(err)
	}
	// Unbounded cycle must be rejected
	if err := eng.LinkTasks(wf.ID, b.ID, a.ID, "on_reject", 0); err == nil {
		t.Fatal("expected error for unbounded cycle")
	}
	// Bounded cycle with max_loops=1 must succeed
	if err := eng.LinkTasks(wf.ID, b.ID, a.ID, "on_reject", 1); err != nil {
		t.Fatal(err)
	}

	runA1, err := eng.DispatchTask(DispatchRequest{TaskID: a.ID})
	if err != nil {
		t.Fatal(err)
	}
	// Complete A -> should auto-dispatch B
	if err := eng.HandleReport(protocol.ReportPayload{
		Protocol: "flow.report/v1", RunID: runA1.ID, AttemptToken: runA1.AttemptToken, Status: "done", Verdict: "pass", Summary: "v1 ready",
	}); err != nil {
		t.Fatal(err)
	}

	// Duplicate / stale fencing token must be rejected
	if err := eng.HandleReport(protocol.ReportPayload{
		Protocol: "flow.report/v1", RunID: runA1.ID, AttemptToken: runA1.AttemptToken, Status: "done", Verdict: "pass",
	}); err == nil {
		t.Fatal("expected fencing rejection for duplicate report")
	}

	tkB, _ := eng.cfg.Store.GetTask(b.ID)
	if tkB.Status != "running" {
		t.Fatalf("expected B running, got %s", tkB.Status)
	}
	runB1, _ := eng.cfg.Store.GetRun(tkB.CurrentRunID)

	// Reject B (loop 1 of 1) -> should loop back to A
	if err := eng.HandleReport(protocol.ReportPayload{
		Protocol: "flow.report/v1", RunID: runB1.ID, AttemptToken: runB1.AttemptToken, Status: "done", Verdict: "reject", Summary: "bug #1",
	}); err != nil {
		t.Fatal(err)
	}

	tkA, _ := eng.cfg.Store.GetTask(a.ID)
	if tkA.Status != "running" || tkA.CurrentRunID == runA1.ID {
		t.Fatalf("expected A re-dispatched, got status=%s run=%s", tkA.Status, tkA.CurrentRunID)
	}
	runA2, _ := eng.cfg.Store.GetRun(tkA.CurrentRunID)
	_ = eng.HandleReport(protocol.ReportPayload{
		Protocol: "flow.report/v1", RunID: runA2.ID, AttemptToken: runA2.AttemptToken, Status: "done", Verdict: "pass",
	})

	tkB, _ = eng.cfg.Store.GetTask(b.ID)
	runB2, _ := eng.cfg.Store.GetRun(tkB.CurrentRunID)
	// Reject B second time -> exceeds max_loops=1 -> must escalate to gate_pending
	_ = eng.HandleReport(protocol.ReportPayload{
		Protocol: "flow.report/v1", RunID: runB2.ID, AttemptToken: runB2.AttemptToken, Status: "done", Verdict: "reject", Summary: "still broken",
	})

	tkB, _ = eng.cfg.Store.GetTask(b.ID)
	if tkB.Status != "gate_pending" {
		t.Fatalf("expected B escalated to gate_pending after max_loops, got %s", tkB.Status)
	}
	_ = eng.ControlTask(a.ID, "cancel")
	_ = eng.ControlTask(b.ID, "cancel")
}

func TestCrossWorkflowMutexLock(t *testing.T) {
	eng := newTestEngine(t)
	wf1, _ := eng.CreateWorkflow("wf-1", t.TempDir())
	wf2, _ := eng.CreateWorkflow("wf-2", t.TempDir())

	t1, _ := eng.UpsertTask(store.Task{WfID: wf1.ID, DisplayName: "HW-1", Kind: "worker", Adapter: "test_sleep", Locks: []string{"board-01"}})
	t2, _ := eng.UpsertTask(store.Task{WfID: wf2.ID, DisplayName: "HW-2", Kind: "worker", Adapter: "test_sleep", Locks: []string{"board-01"}})

	r1, err := eng.DispatchTask(DispatchRequest{TaskID: t1.ID})
	if err != nil {
		t.Fatal(err)
	}
	r2, err := eng.DispatchTask(DispatchRequest{TaskID: t2.ID})
	if err != nil {
		t.Fatal(err)
	}
	if r2.Status != "queued_lock" {
		t.Fatalf("expected t2 queued_lock while t1 holds board-01, got %s", r2.Status)
	}

	// Complete t1 -> t2 should automatically acquire board-01 and start running
	_ = eng.HandleReport(protocol.ReportPayload{
		Protocol: "flow.report/v1", RunID: r1.ID, AttemptToken: r1.AttemptToken, Status: "done", Verdict: "pass",
	})
	t2Now, _ := eng.cfg.Store.GetTask(t2.ID)
	if t2Now.Status != "running" {
		t.Fatalf("expected t2 woken up and running after t1 released lock, got %s", t2Now.Status)
	}
	_ = eng.ControlTask(t2.ID, "cancel")
	_ = os.RemoveAll(eng.cfg.StateDir)
}

func TestDispatchBlocksUnmetUpstreamsAndMissingEnv(t *testing.T) {
	eng := newTestEngine(t)
	eng.cfg.Adapters.Adapters["need_env"] = adapter.Profile{
		Mode:        "oneshot",
		CmdOneshot:  []string{"sleep", "5"},
		RequiredEnv: []string{"HYPRFLOW_TEST_MISSING_SECRET"},
	}

	wf, err := eng.CreateWorkflow("guard-test", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t1, _ := eng.UpsertTask(store.Task{WfID: wf.ID, DisplayName: "Step 1", Kind: "worker", Adapter: "test_sleep"})
	t2, _ := eng.UpsertTask(store.Task{WfID: wf.ID, DisplayName: "Step 2", Kind: "worker", Adapter: "test_sleep"})
	tEnv, _ := eng.UpsertTask(store.Task{WfID: wf.ID, DisplayName: "Env Check", Kind: "worker", Adapter: "need_env"})
	if err := eng.LinkTasks(wf.ID, t1.ID, t2.ID, "on_pass", 0); err != nil {
		t.Fatal(err)
	}

	// Dispatching Step 2 before Step 1 is done must fail unless Force=true
	if _, err := eng.DispatchTask(DispatchRequest{TaskID: t2.ID}); err == nil {
		t.Fatal("expected error dispatching task with unmet on_pass upstream")
	}
	run2, err := eng.DispatchTask(DispatchRequest{TaskID: t2.ID, Force: true})
	if err != nil {
		t.Fatalf("expected Force=true dispatch to succeed, got %v", err)
	}
	if run2.Status != "running" {
		t.Fatalf("expected running, got %s", run2.Status)
	}
	_ = eng.ControlTask(t2.ID, "cancel")

	// Missing required_env must fail preflight before spawning
	if _, err := eng.DispatchTask(DispatchRequest{TaskID: tEnv.ID}); err == nil {
		t.Fatal("expected preflight error for missing required_env")
	}
}

func TestUnlinkTasks(t *testing.T) {
	eng := newTestEngine(t)
	wf, err := eng.CreateWorkflow("unlink-test", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a, _ := eng.UpsertTask(store.Task{WfID: wf.ID, DisplayName: "A", Kind: "worker", Adapter: "test_sleep"})
	b, _ := eng.UpsertTask(store.Task{WfID: wf.ID, DisplayName: "B", Kind: "worker", Adapter: "test_sleep"})

	if err := eng.LinkTasks(wf.ID, a.ID, b.ID, "on_pass", 0); err != nil {
		t.Fatal(err)
	}
	if err := eng.LinkTasks(wf.ID, b.ID, a.ID, "on_reject", 2); err != nil {
		t.Fatal(err)
	}

	// Unlink specific condition
	if err := eng.UnlinkTasks(wf.ID, a.ID, b.ID, "on_pass"); err != nil {
		t.Fatalf("expected unlink on_pass to succeed, got %v", err)
	}
	// Unlinking again must report not found
	if err := eng.UnlinkTasks(wf.ID, a.ID, b.ID, "on_pass"); err == nil {
		t.Fatal("expected error unlinking already-deleted edge")
	}
	// Wildcard unlink (empty condition) removes remaining on_reject edge
	if err := eng.UnlinkTasks(wf.ID, b.ID, a.ID, ""); err != nil {
		t.Fatalf("expected wildcard unlink to succeed, got %v", err)
	}
	edges, err := eng.cfg.Store.ListEdgesByWorkflow(wf.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(edges) != 0 {
		t.Fatalf("expected 0 edges remaining, got %d", len(edges))
	}
}

func TestDebugOnFixLoopAndActiveBrake(t *testing.T) {
	eng := newTestEngine(t)

	// Subcase 1: Clean first-pass completes workflow even when optional on_reject Debug node stays pending
	wfClean, err := eng.CreateWorkflow("debug-clean-pass", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	review, _ := eng.UpsertTask(store.Task{WfID: wfClean.ID, DisplayName: "1. Review", Kind: "worker", Adapter: "test_sleep"})
	coder, _ := eng.UpsertTask(store.Task{WfID: wfClean.ID, DisplayName: "2. Coder", Kind: "worker", Adapter: "test_sleep"})
	lab, _ := eng.UpsertTask(store.Task{WfID: wfClean.ID, DisplayName: "3. Lab", Kind: "worker", Adapter: "test_sleep"})
	dbg, _ := eng.UpsertTask(store.Task{WfID: wfClean.ID, DisplayName: "3d. Debug", Kind: "worker", Adapter: "test_sleep"})

	if err := eng.LinkTasks(wfClean.ID, review.ID, coder.ID, "on_pass", 0); err != nil {
		t.Fatal(err)
	}
	if err := eng.LinkTasks(wfClean.ID, coder.ID, lab.ID, "on_pass", 0); err != nil {
		t.Fatal(err)
	}
	if err := eng.LinkTasks(wfClean.ID, lab.ID, dbg.ID, "on_reject", 2); err != nil {
		t.Fatal(err)
	}
	if err := eng.LinkTasks(wfClean.ID, dbg.ID, coder.ID, "on_fix", 2); err != nil {
		t.Fatal(err)
	}

	// on_fix incoming edge to Coder must NOT block initial 1 -> 2 fan-in!
	rRev, err := eng.DispatchTask(DispatchRequest{TaskID: review.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := eng.HandleReport(protocol.ReportPayload{
		Protocol: "flow.report/v1", RunID: rRev.ID, AttemptToken: rRev.AttemptToken, Status: "done", Verdict: "pass", Summary: "spec ok",
	}); err != nil {
		t.Fatal(err)
	}
	tkCoder, _ := eng.cfg.Store.GetTask(coder.ID)
	if tkCoder.Status != "running" {
		t.Fatalf("expected Coder auto-dispatched despite pending Debug on_fix edge, got %s", tkCoder.Status)
	}
	rCod, _ := eng.cfg.Store.GetRun(tkCoder.CurrentRunID)
	_ = eng.HandleReport(protocol.ReportPayload{
		Protocol: "flow.report/v1", RunID: rCod.ID, AttemptToken: rCod.AttemptToken, Status: "done", Verdict: "pass", Summary: "built",
	})
	tkLab, _ := eng.cfg.Store.GetTask(lab.ID)
	if tkLab.Status != "running" {
		t.Fatalf("expected Lab running, got %s", tkLab.Status)
	}
	rLab, _ := eng.cfg.Store.GetRun(tkLab.CurrentRunID)
	_ = eng.HandleReport(protocol.ReportPayload{
		Protocol: "flow.report/v1", RunID: rLab.ID, AttemptToken: rLab.AttemptToken, Status: "done", Verdict: "pass", Summary: "lab green",
	})
	wfState, _ := eng.cfg.Store.GetWorkflow(wfClean.ID)
	if wfState.Status != "done" {
		t.Fatalf("expected workflow done when optional Debug node never triggered, got %s", wfState.Status)
	}

	// Subcase 2: Lab reject -> Debug -> on_fix -> Coder -> Lab, plus Debug active brake (blocked)
	wfFix, _ := eng.CreateWorkflow("debug-fix-loop", t.TempDir())
	c2, _ := eng.UpsertTask(store.Task{WfID: wfFix.ID, DisplayName: "2. Coder", Kind: "worker", Adapter: "test_sleep", Instruction: "Build firmware"})
	l2, _ := eng.UpsertTask(store.Task{WfID: wfFix.ID, DisplayName: "3. Lab", Kind: "worker", Adapter: "test_sleep"})
	d2, _ := eng.UpsertTask(store.Task{WfID: wfFix.ID, DisplayName: "3d. Debug", Kind: "worker", Adapter: "test_sleep"})
	_ = eng.LinkTasks(wfFix.ID, c2.ID, l2.ID, "on_pass", 0)
	_ = eng.LinkTasks(wfFix.ID, l2.ID, d2.ID, "on_reject", 2)
	_ = eng.LinkTasks(wfFix.ID, d2.ID, c2.ID, "on_fix", 2)

	rc, _ := eng.DispatchTask(DispatchRequest{TaskID: c2.ID})
	_ = eng.HandleReport(protocol.ReportPayload{Protocol: "flow.report/v1", RunID: rc.ID, AttemptToken: rc.AttemptToken, Status: "done", Verdict: "pass", Summary: "v1"})
	tkL2, _ := eng.cfg.Store.GetTask(l2.ID)
	rl1, _ := eng.cfg.Store.GetRun(tkL2.CurrentRunID)
	// Lab fails -> triggers Debug (not Coder!)
	_ = eng.HandleReport(protocol.ReportPayload{Protocol: "flow.report/v1", RunID: rl1.ID, AttemptToken: rl1.AttemptToken, Status: "done", Verdict: "reject", Summary: "kernel panic in wdo_rx"})

	tkD2, _ := eng.cfg.Store.GetTask(d2.ID)
	if tkD2.Status != "running" {
		t.Fatalf("expected Debug running after Lab reject, got %s", tkD2.Status)
	}
	tkC2Mid, _ := eng.cfg.Store.GetTask(c2.ID)
	if tkC2Mid.Status != "done" {
		t.Fatalf("expected Coder still done while Debug investigates, got %s", tkC2Mid.Status)
	}

	// Debug produces root-cause fix plan -> on_fix auto-dispatches Coder!
	rd1, _ := eng.cfg.Store.GetRun(tkD2.CurrentRunID)
	_ = eng.HandleReport(protocol.ReportPayload{Protocol: "flow.report/v1", RunID: rd1.ID, AttemptToken: rd1.AttemptToken, Status: "done", Verdict: "pass", Summary: "Fix null deref in rj_wdo.c:120"})

	tkC2Fix, _ := eng.cfg.Store.GetTask(c2.ID)
	if tkC2Fix.Status != "running" || tkC2Fix.CurrentRunID == rc.ID {
		t.Fatalf("expected Coder re-dispatched via on_fix, got status=%s", tkC2Fix.Status)
	}
	rc2, _ := eng.cfg.Store.GetRun(tkC2Fix.CurrentRunID)
	_ = eng.HandleReport(protocol.ReportPayload{Protocol: "flow.report/v1", RunID: rc2.ID, AttemptToken: rc2.AttemptToken, Status: "done", Verdict: "pass", Summary: "v2 built"})

	// Lab fails 2nd time (env fault) -> Debug actively brakes with status="blocked" -> Coder must NOT run!
	tkL2b, _ := eng.cfg.Store.GetTask(l2.ID)
	rl2, _ := eng.cfg.Store.GetRun(tkL2b.CurrentRunID)
	_ = eng.HandleReport(protocol.ReportPayload{Protocol: "flow.report/v1", RunID: rl2.ID, AttemptToken: rl2.AttemptToken, Status: "done", Verdict: "reject", Summary: "TFTP timeout"})
	tkD2b, _ := eng.cfg.Store.GetTask(d2.ID)
	rd2, _ := eng.cfg.Store.GetRun(tkD2b.CurrentRunID)
	_ = eng.HandleReport(protocol.ReportPayload{Protocol: "flow.report/v1", RunID: rd2.ID, AttemptToken: rd2.AttemptToken, Status: "blocked", Summary: "AP power disconnected; env fault"})

	tkD2After, _ := eng.cfg.Store.GetTask(d2.ID)
	tkC2After, _ := eng.cfg.Store.GetTask(c2.ID)
	if tkD2After.Status != "blocked" {
		t.Fatalf("expected Debug blocked, got %s", tkD2After.Status)
	}
	if tkC2After.CurrentRunID != rc2.ID || tkC2After.Status != "done" {
		t.Fatalf("expected Coder NOT re-dispatched when Debug brakes with blocked, got status=%s", tkC2After.Status)
	}
}
