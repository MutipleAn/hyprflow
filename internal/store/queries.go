package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

var ErrNotFound = errors.New("not found")

type Workflow struct {
	ID           string `json:"id"`
	DisplayName  string `json:"display_name"`
	Workdir      string `json:"workdir"`
	Status       string `json:"status"`
	MasterTaskID string `json:"master_task_id"`
	CreatedAt    int64  `json:"created_at"`
	UpdatedAt    int64  `json:"updated_at"`
}

type Task struct {
	ID                string   `json:"id"`
	WfID              string   `json:"wf_id"`
	DisplayName       string   `json:"display_name"`
	Kind              string   `json:"kind"` // worker | gate | master
	Adapter           string   `json:"adapter"`
	Host              string   `json:"host"`
	Workdir           string   `json:"workdir"`
	ContextMode       string   `json:"context_mode"` // fresh | resume
	SessionID         string   `json:"session_id"`
	Locks             []string `json:"locks"`
	ExpectedArtifacts []string `json:"expected_artifacts"`
	Instruction       string   `json:"instruction"`
	TimeoutSec        int      `json:"timeout_sec"`
	NotifyMaster      bool     `json:"notify_master,omitempty"`
	Status            string   `json:"status"`
	CurrentRunID      string   `json:"current_run_id"`
	CreatedAt         int64    `json:"created_at"`
	UpdatedAt         int64    `json:"updated_at"`
}

type TaskEdge struct {
	ID         int64  `json:"id"`
	WfID       string `json:"wf_id"`
	FromTaskID string `json:"from_task_id"`
	ToTaskID   string `json:"to_task_id"`
	Condition  string `json:"condition"` // on_pass | on_reject | always
	MaxLoops   int    `json:"max_loops"`
	LoopCount  int    `json:"loop_count"`
}

type TaskRun struct {
	ID              string `json:"id"`
	WfID            string `json:"wf_id"`
	TaskID          string `json:"task_id"`
	AttemptToken    string `json:"attempt_token"`
	Status          string `json:"status"`
	Verdict         string `json:"verdict"`
	Summary         string `json:"summary"`
	PromptPath      string `json:"prompt_path"`
	PtyID           string `json:"pty_id"`
	HumanIntervened bool   `json:"human_intervened"`
	ExitCode        *int   `json:"exit_code,omitempty"`
	StartedAt       int64  `json:"started_at"`
	FinishedAt      *int64 `json:"finished_at,omitempty"`
}

type Artifact struct {
	ID        string `json:"id"`
	WfID      string `json:"wf_id"`
	TaskID    string `json:"task_id"`
	RunID     string `json:"run_id"`
	Role      string `json:"role"`
	Version   int    `json:"version"`
	Path      string `json:"path"`
	SHA256    string `json:"sha256"`
	CreatedAt int64  `json:"created_at"`
}

type ResourceLock struct {
	LockKey      string `json:"lock_key"`
	HolderWfID   string `json:"holder_wf_id"`
	HolderTaskID string `json:"holder_task_id"`
	HolderRunID  string `json:"holder_run_id"`
	AcquiredAt   int64  `json:"acquired_at"`
}

type Decision struct {
	ID        int64  `json:"id"`
	WfID      string `json:"wf_id"`
	Content   string `json:"content"`
	Active    bool   `json:"active"`
	CreatedAt int64  `json:"created_at"`
}

type Event struct {
	Seq         int64           `json:"seq"`
	WfID        string          `json:"wf_id"`
	TaskID      string          `json:"task_id,omitempty"`
	EventType   string          `json:"event_type"`
	PayloadJSON json.RawMessage `json:"payload"`
	CreatedAt   int64           `json:"created_at"`
}

type MasterNotification struct {
	ID            int64    `json:"id"`
	WfID          string   `json:"wf_id"`
	TaskID        string   `json:"task_id,omitempty"`
	EventType     string   `json:"event_type"`
	Summary       string   `json:"summary"`
	ArtifactPaths []string `json:"artifact_paths,omitempty"`
	Status        string   `json:"status"` // pending | delivered | acked
	CreatedAt     int64    `json:"created_at"`
	DeliveredAt   *int64   `json:"delivered_at,omitempty"`
}

func nowUnix() int64 { return time.Now().Unix() }

// --- Workflows ---

func (s *Store) CreateWorkflow(w Workflow) error {
	now := nowUnix()
	if w.CreatedAt == 0 {
		w.CreatedAt = now
	}
	w.UpdatedAt = now
	if w.Status == "" {
		w.Status = "idle"
	}
	_, err := s.db.Exec(
		`INSERT INTO workflows (id, display_name, workdir, status, master_task_id, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		w.ID, w.DisplayName, w.Workdir, w.Status, w.MasterTaskID, w.CreatedAt, w.UpdatedAt,
	)
	return err
}

func (s *Store) GetWorkflow(id string) (Workflow, error) {
	var w Workflow
	err := s.db.QueryRow(
		`SELECT id, display_name, workdir, status, master_task_id, created_at, updated_at
		 FROM workflows WHERE id = ?`, id,
	).Scan(&w.ID, &w.DisplayName, &w.Workdir, &w.Status, &w.MasterTaskID, &w.CreatedAt, &w.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return w, ErrNotFound
	}
	return w, err
}

func (s *Store) ListWorkflows() ([]Workflow, error) {
	rows, err := s.db.Query(
		`SELECT id, display_name, workdir, status, master_task_id, created_at, updated_at
		 FROM workflows ORDER BY updated_at DESC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Workflow
	for rows.Next() {
		var w Workflow
		if err := rows.Scan(&w.ID, &w.DisplayName, &w.Workdir, &w.Status, &w.MasterTaskID, &w.CreatedAt, &w.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func (s *Store) RenameWorkflow(id, displayName string) error {
	res, err := s.db.Exec(`UPDATE workflows SET display_name = ?, updated_at = ? WHERE id = ?`, displayName, nowUnix(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) UpdateWorkflowStatus(id, status string) error {
	_, err := s.db.Exec(`UPDATE workflows SET status = ?, updated_at = ? WHERE id = ?`, status, nowUnix(), id)
	return err
}

func (s *Store) SetWorkflowMasterTask(wfID, masterTaskID string) error {
	_, err := s.db.Exec(`UPDATE workflows SET master_task_id = ?, updated_at = ? WHERE id = ?`, masterTaskID, nowUnix(), wfID)
	return err
}

// --- Tasks ---

func (s *Store) UpsertTask(t Task) error {
	now := nowUnix()
	if t.CreatedAt == 0 {
		t.CreatedAt = now
	}
	t.UpdatedAt = now
	if t.Host == "" {
		t.Host = "local"
	}
	if t.ContextMode == "" {
		t.ContextMode = "fresh"
	}
	if t.TimeoutSec <= 0 {
		t.TimeoutSec = 1800
	}
	if t.Status == "" {
		t.Status = "pending"
	}
	locksJSON, _ := json.Marshal(nonNilSlice(t.Locks))
	expJSON, _ := json.Marshal(nonNilSlice(t.ExpectedArtifacts))

	_, err := s.db.Exec(
		`INSERT INTO tasks (
			id, wf_id, display_name, kind, adapter, host, workdir, context_mode, session_id,
			locks_json, expected_artifacts_json, instruction_template, timeout_sec, notify_master, status, current_run_id, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			display_name = excluded.display_name,
			kind = excluded.kind,
			adapter = excluded.adapter,
			host = excluded.host,
			workdir = excluded.workdir,
			context_mode = excluded.context_mode,
			locks_json = excluded.locks_json,
			expected_artifacts_json = excluded.expected_artifacts_json,
			instruction_template = excluded.instruction_template,
			timeout_sec = excluded.timeout_sec,
			notify_master = excluded.notify_master,
			updated_at = excluded.updated_at`,
		t.ID, t.WfID, t.DisplayName, t.Kind, t.Adapter, t.Host, t.Workdir, t.ContextMode, t.SessionID,
		string(locksJSON), string(expJSON), t.Instruction, t.TimeoutSec, boolToInt(t.NotifyMaster), t.Status, t.CurrentRunID, t.CreatedAt, t.UpdatedAt,
	)
	return err
}

func scanTask(row interface{ Scan(...any) error }) (Task, error) {
	var t Task
	var locksStr, expStr string
	var nm int
	err := row.Scan(
		&t.ID, &t.WfID, &t.DisplayName, &t.Kind, &t.Adapter, &t.Host, &t.Workdir,
		&t.ContextMode, &t.SessionID, &locksStr, &expStr, &t.Instruction,
		&t.TimeoutSec, &nm, &t.Status, &t.CurrentRunID, &t.CreatedAt, &t.UpdatedAt,
	)
	if err != nil {
		return t, err
	}
	t.NotifyMaster = nm != 0
	_ = json.Unmarshal([]byte(locksStr), &t.Locks)
	_ = json.Unmarshal([]byte(expStr), &t.ExpectedArtifacts)
	if t.Locks == nil {
		t.Locks = []string{}
	}
	if t.ExpectedArtifacts == nil {
		t.ExpectedArtifacts = []string{}
	}
	return t, nil
}

const taskCols = `id, wf_id, display_name, kind, adapter, host, workdir, context_mode, session_id,
	locks_json, expected_artifacts_json, instruction_template, timeout_sec, notify_master, status, current_run_id, created_at, updated_at`

func (s *Store) GetTask(id string) (Task, error) {
	t, err := scanTask(s.db.QueryRow(`SELECT `+taskCols+` FROM tasks WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return t, ErrNotFound
	}
	return t, err
}

func (s *Store) ListTasksByWorkflow(wfID string) ([]Task, error) {
	rows, err := s.db.Query(`SELECT `+taskCols+` FROM tasks WHERE wf_id = ? ORDER BY created_at ASC`, wfID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) ListTasksByStatus(status string) ([]Task, error) {
	rows, err := s.db.Query(`SELECT `+taskCols+` FROM tasks WHERE status = ? ORDER BY updated_at ASC`, status)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) RenameTask(id, displayName string) error {
	res, err := s.db.Exec(`UPDATE tasks SET display_name = ?, updated_at = ? WHERE id = ?`, displayName, nowUnix(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) UpdateTaskStatus(id, status, currentRunID string) error {
	if currentRunID != "" {
		_, err := s.db.Exec(`UPDATE tasks SET status = ?, current_run_id = ?, updated_at = ? WHERE id = ?`, status, currentRunID, nowUnix(), id)
		return err
	}
	_, err := s.db.Exec(`UPDATE tasks SET status = ?, updated_at = ? WHERE id = ?`, status, nowUnix(), id)
	return err
}

func (s *Store) UpdateTaskSessionID(id, sessionID string) error {
	_, err := s.db.Exec(`UPDATE tasks SET session_id = ?, updated_at = ? WHERE id = ?`, sessionID, nowUnix(), id)
	return err
}

func (s *Store) DeleteTask(id string) error {
	res, err := s.db.Exec(`DELETE FROM tasks WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// --- Edges ---

func (s *Store) UpsertEdge(e TaskEdge) error {
	if e.Condition == "" {
		e.Condition = "on_pass"
	}
	_, err := s.db.Exec(
		`INSERT INTO task_edges (wf_id, from_task_id, to_task_id, condition, max_loops, loop_count)
		 VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT(wf_id, from_task_id, to_task_id, condition) DO UPDATE SET
			max_loops = excluded.max_loops`,
		e.WfID, e.FromTaskID, e.ToTaskID, e.Condition, e.MaxLoops, e.LoopCount,
	)
	return err
}

func (s *Store) DeleteEdge(wfID, fromID, toID, condition string) (int64, error) {
	var (
		res sql.Result
		err error
	)
	if condition == "" {
		res, err = s.db.Exec(
			`DELETE FROM task_edges WHERE wf_id = ? AND from_task_id = ? AND to_task_id = ?`,
			wfID, fromID, toID,
		)
	} else {
		res, err = s.db.Exec(
			`DELETE FROM task_edges WHERE wf_id = ? AND from_task_id = ? AND to_task_id = ? AND condition = ?`,
			wfID, fromID, toID, condition,
		)
	}
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (s *Store) ListEdgesByWorkflow(wfID string) ([]TaskEdge, error) {
	rows, err := s.db.Query(
		`SELECT id, wf_id, from_task_id, to_task_id, condition, max_loops, loop_count
		 FROM task_edges WHERE wf_id = ? ORDER BY id ASC`, wfID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TaskEdge
	for rows.Next() {
		var e TaskEdge
		if err := rows.Scan(&e.ID, &e.WfID, &e.FromTaskID, &e.ToTaskID, &e.Condition, &e.MaxLoops, &e.LoopCount); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) IncrementEdgeLoopCount(edgeID int64) (int, error) {
	_, err := s.db.Exec(`UPDATE task_edges SET loop_count = loop_count + 1 WHERE id = ?`, edgeID)
	if err != nil {
		return 0, err
	}
	var cnt int
	err = s.db.QueryRow(`SELECT loop_count FROM task_edges WHERE id = ?`, edgeID).Scan(&cnt)
	return cnt, err
}

// --- Runs ---

func (s *Store) CreateRun(r TaskRun) error {
	if r.StartedAt == 0 {
		r.StartedAt = nowUnix()
	}
	_, err := s.db.Exec(
		`INSERT INTO task_runs (id, wf_id, task_id, attempt_token, status, verdict, summary, prompt_path, pty_id, human_intervened, started_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.ID, r.WfID, r.TaskID, r.AttemptToken, r.Status, r.Verdict, r.Summary, r.PromptPath, r.PtyID, boolToInt(r.HumanIntervened), r.StartedAt,
	)
	return err
}

func scanRun(row interface{ Scan(...any) error }) (TaskRun, error) {
	var r TaskRun
	var hi int
	var exitCode sql.NullInt64
	var fin sql.NullInt64
	err := row.Scan(
		&r.ID, &r.WfID, &r.TaskID, &r.AttemptToken, &r.Status, &r.Verdict,
		&r.Summary, &r.PromptPath, &r.PtyID, &hi, &exitCode, &r.StartedAt, &fin,
	)
	if err != nil {
		return r, err
	}
	r.HumanIntervened = hi != 0
	if exitCode.Valid {
		v := int(exitCode.Int64)
		r.ExitCode = &v
	}
	if fin.Valid {
		v := fin.Int64
		r.FinishedAt = &v
	}
	return r, nil
}

const runCols = `id, wf_id, task_id, attempt_token, status, verdict, summary, prompt_path, pty_id, human_intervened, exit_code, started_at, finished_at`

func (s *Store) GetRun(id string) (TaskRun, error) {
	r, err := scanRun(s.db.QueryRow(`SELECT `+runCols+` FROM task_runs WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrNotFound
	}
	return r, err
}

func (s *Store) GetRunByToken(token string) (TaskRun, error) {
	r, err := scanRun(s.db.QueryRow(`SELECT `+runCols+` FROM task_runs WHERE attempt_token = ?`, token))
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrNotFound
	}
	return r, err
}

func (s *Store) FinishRun(id, status, verdict, summary string, exitCode *int) error {
	now := nowUnix()
	var ec any
	if exitCode != nil {
		ec = *exitCode
	}
	_, err := s.db.Exec(
		`UPDATE task_runs SET status = ?, verdict = ?, summary = ?, exit_code = COALESCE(?, exit_code), finished_at = ? WHERE id = ?`,
		status, verdict, summary, ec, now, id,
	)
	return err
}

func (s *Store) MarkRunHumanIntervened(id string) error {
	_, err := s.db.Exec(`UPDATE task_runs SET human_intervened = 1 WHERE id = ?`, id)
	return err
}

func (s *Store) UpdateRunSummary(id, summary string) error {
	_, err := s.db.Exec(`UPDATE task_runs SET summary = ? WHERE id = ?`, summary, id)
	return err
}

// --- Artifacts ---

func (s *Store) CreateArtifact(a Artifact) (Artifact, error) {
	if a.CreatedAt == 0 {
		a.CreatedAt = nowUnix()
	}
	var maxVer sql.NullInt64
	_ = s.db.QueryRow(
		`SELECT MAX(version) FROM artifacts WHERE wf_id = ? AND task_id = ? AND role = ?`,
		a.WfID, a.TaskID, a.Role,
	).Scan(&maxVer)
	a.Version = int(maxVer.Int64) + 1
	_, err := s.db.Exec(
		`INSERT INTO artifacts (id, wf_id, task_id, run_id, role, version, path, sha256, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		a.ID, a.WfID, a.TaskID, a.RunID, a.Role, a.Version, a.Path, a.SHA256, a.CreatedAt,
	)
	return a, err
}

func (s *Store) GetArtifact(id string) (Artifact, error) {
	var a Artifact
	err := s.db.QueryRow(
		`SELECT id, wf_id, task_id, run_id, role, version, path, sha256, created_at FROM artifacts WHERE id = ?`, id,
	).Scan(&a.ID, &a.WfID, &a.TaskID, &a.RunID, &a.Role, &a.Version, &a.Path, &a.SHA256, &a.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return a, ErrNotFound
	}
	return a, err
}

func (s *Store) ListArtifactsByWorkflow(wfID string) ([]Artifact, error) {
	rows, err := s.db.Query(
		`SELECT id, wf_id, task_id, run_id, role, version, path, sha256, created_at
		 FROM artifacts WHERE wf_id = ? ORDER BY created_at DESC`, wfID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Artifact
	for rows.Next() {
		var a Artifact
		if err := rows.Scan(&a.ID, &a.WfID, &a.TaskID, &a.RunID, &a.Role, &a.Version, &a.Path, &a.SHA256, &a.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// --- Resource Locks (Cross-Workflow Mutex) ---

// TryAcquireLocks atomically acquires all requested lock keys or fails without partial acquisition.
func (s *Store) TryAcquireLocks(keys []string, wfID, taskID, runID string) (bool, string, error) {
	if len(keys) == 0 {
		return true, "", nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return false, "", err
	}
	defer func() { _ = tx.Rollback() }()

	now := nowUnix()
	for _, k := range keys {
		var holderRun string
		err := tx.QueryRow(`SELECT holder_run_id FROM resource_locks WHERE lock_key = ?`, k).Scan(&holderRun)
		if err == nil {
			if holderRun == runID {
				continue
			}
			return false, k, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return false, "", err
		}
		if _, err := tx.Exec(
			`INSERT INTO resource_locks (lock_key, holder_wf_id, holder_task_id, holder_run_id, acquired_at)
			 VALUES (?, ?, ?, ?, ?)`, k, wfID, taskID, runID, now,
		); err != nil {
			return false, "", err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, "", err
	}
	return true, "", nil
}

func (s *Store) ReleaseLocksByRun(runID string) ([]string, error) {
	rows, err := s.db.Query(`SELECT lock_key FROM resource_locks WHERE holder_run_id = ?`, runID)
	if err != nil {
		return nil, err
	}
	var keys []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err == nil {
			keys = append(keys, k)
		}
	}
	_ = rows.Close()
	if len(keys) == 0 {
		return nil, nil
	}
	_, err = s.db.Exec(`DELETE FROM resource_locks WHERE holder_run_id = ?`, runID)
	return keys, err
}

func (s *Store) ListLocks() ([]ResourceLock, error) {
	rows, err := s.db.Query(`SELECT lock_key, holder_wf_id, holder_task_id, holder_run_id, acquired_at FROM resource_locks ORDER BY lock_key ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ResourceLock
	for rows.Next() {
		var l ResourceLock
		if err := rows.Scan(&l.LockKey, &l.HolderWfID, &l.HolderTaskID, &l.HolderRunID, &l.AcquiredAt); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// --- Decisions (Master /clear persistent memory) ---

func (s *Store) AddDecision(wfID, content string, supersedeID int64) (Decision, error) {
	if supersedeID > 0 {
		_, _ = s.db.Exec(`UPDATE decisions SET active = 0 WHERE id = ? AND wf_id = ?`, supersedeID, wfID)
	}
	now := nowUnix()
	res, err := s.db.Exec(
		`INSERT INTO decisions (wf_id, content, active, created_at) VALUES (?, ?, 1, ?)`,
		wfID, content, now,
	)
	if err != nil {
		return Decision{}, err
	}
	id, _ := res.LastInsertId()
	return Decision{ID: id, WfID: wfID, Content: content, Active: true, CreatedAt: now}, nil
}

func (s *Store) ListActiveDecisions(wfID string) ([]Decision, error) {
	rows, err := s.db.Query(
		`SELECT id, wf_id, content, active, created_at FROM decisions WHERE wf_id = ? AND active = 1 ORDER BY id ASC`, wfID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Decision
	for rows.Next() {
		var d Decision
		var act int
		if err := rows.Scan(&d.ID, &d.WfID, &d.Content, &act, &d.CreatedAt); err != nil {
			return nil, err
		}
		d.Active = act != 0
		out = append(out, d)
	}
	return out, rows.Err()
}

// --- Events ---

func (s *Store) AppendEvent(wfID, taskID, eventType string, payload any) (Event, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return Event{}, fmt.Errorf("marshal event payload: %w", err)
	}
	now := nowUnix()
	res, err := s.db.Exec(
		`INSERT INTO events (wf_id, task_id, event_type, payload_json, created_at) VALUES (?, ?, ?, ?, ?)`,
		wfID, taskID, eventType, string(raw), now,
	)
	if err != nil {
		return Event{}, err
	}
	seq, _ := res.LastInsertId()
	return Event{
		Seq:         seq,
		WfID:        wfID,
		TaskID:      taskID,
		EventType:   eventType,
		PayloadJSON: raw,
		CreatedAt:   now,
	}, nil
}

func (s *Store) ListEventsAfter(wfID string, afterSeq int64, limit int) ([]Event, error) {
	if limit <= 0 {
		limit = 50
	}
	var rows *sql.Rows
	var err error
	if wfID == "" {
		rows, err = s.db.Query(
			`SELECT seq, wf_id, task_id, event_type, payload_json, created_at FROM events WHERE seq > ? ORDER BY seq ASC LIMIT ?`,
			afterSeq, limit,
		)
	} else {
		rows, err = s.db.Query(
			`SELECT seq, wf_id, task_id, event_type, payload_json, created_at FROM events WHERE wf_id = ? AND seq > ? ORDER BY seq ASC LIMIT ?`,
			wfID, afterSeq, limit,
		)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		var e Event
		var p string
		if err := rows.Scan(&e.Seq, &e.WfID, &e.TaskID, &e.EventType, &p, &e.CreatedAt); err != nil {
			return nil, err
		}
		e.PayloadJSON = json.RawMessage(p)
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) ListRecentEvents(wfID string, limit int) ([]Event, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.db.Query(
		`SELECT seq, wf_id, task_id, event_type, payload_json, created_at
		 FROM (SELECT seq, wf_id, task_id, event_type, payload_json, created_at
		       FROM events WHERE wf_id = ? ORDER BY seq DESC LIMIT ?)
		 ORDER BY seq ASC`, wfID, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		var e Event
		var p string
		if err := rows.Scan(&e.Seq, &e.WfID, &e.TaskID, &e.EventType, &p, &e.CreatedAt); err != nil {
			return nil, err
		}
		e.PayloadJSON = json.RawMessage(p)
		out = append(out, e)
	}
	return out, rows.Err()
}

// --- Master Inbox Notifications ---

func (s *Store) EnqueueMasterNotification(n MasterNotification) (MasterNotification, error) {
	if n.CreatedAt == 0 {
		n.CreatedAt = nowUnix()
	}
	if n.Status == "" {
		n.Status = "pending"
	}
	artJSON, _ := json.Marshal(nonNilSlice(n.ArtifactPaths))
	res, err := s.db.Exec(
		`INSERT INTO master_inbox (wf_id, task_id, event_type, summary, artifact_paths_json, status, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		n.WfID, n.TaskID, n.EventType, n.Summary, string(artJSON), n.Status, n.CreatedAt,
	)
	if err != nil {
		return MasterNotification{}, err
	}
	n.ID, _ = res.LastInsertId()
	return n, nil
}

func scanMasterNotification(row interface{ Scan(...any) error }) (MasterNotification, error) {
	var n MasterNotification
	var artStr string
	var del sql.NullInt64
	err := row.Scan(&n.ID, &n.WfID, &n.TaskID, &n.EventType, &n.Summary, &artStr, &n.Status, &n.CreatedAt, &del)
	if err != nil {
		return n, err
	}
	_ = json.Unmarshal([]byte(artStr), &n.ArtifactPaths)
	if del.Valid {
		v := del.Int64
		n.DeliveredAt = &v
	}
	return n, nil
}

func (s *Store) ListUnreadMasterNotifications(wfID string) ([]MasterNotification, error) {
	rows, err := s.db.Query(
		`SELECT id, wf_id, task_id, event_type, summary, artifact_paths_json, status, created_at, delivered_at
		 FROM master_inbox WHERE wf_id = ? AND status IN ('pending', 'delivered') ORDER BY id ASC`,
		wfID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MasterNotification
	for rows.Next() {
		n, err := scanMasterNotification(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func (s *Store) ListPendingMasterNotifications() ([]MasterNotification, error) {
	rows, err := s.db.Query(
		`SELECT id, wf_id, task_id, event_type, summary, artifact_paths_json, status, created_at, delivered_at
		 FROM master_inbox WHERE status = 'pending' ORDER BY wf_id ASC, id ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MasterNotification
	for rows.Next() {
		n, err := scanMasterNotification(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func (s *Store) MarkMasterNotificationsDelivered(ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	placeholders := make([]string, len(ids))
	args := make([]any, 0, len(ids)+1)
	args = append(args, nowUnix())
	for i, id := range ids {
		placeholders[i] = "?"
		args = append(args, id)
	}
	query := fmt.Sprintf(
		`UPDATE master_inbox SET status = 'delivered', delivered_at = ? WHERE status = 'pending' AND id IN (%s)`,
		strings.Join(placeholders, ","),
	)
	_, err := s.db.Exec(query, args...)
	return err
}

func (s *Store) AckMasterNotifications(wfID string) (int64, error) {
	res, err := s.db.Exec(
		`UPDATE master_inbox SET status = 'acked' WHERE wf_id = ? AND status IN ('pending', 'delivered')`,
		wfID,
	)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func nonNilSlice(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
