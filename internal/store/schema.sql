CREATE TABLE IF NOT EXISTS workflows (
    id                TEXT PRIMARY KEY,
    display_name      TEXT NOT NULL,
    workdir           TEXT NOT NULL,
    status            TEXT NOT NULL DEFAULT 'idle',
    master_task_id    TEXT NOT NULL DEFAULT '',
    created_at        INTEGER NOT NULL,
    updated_at        INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS tasks (
    id                      TEXT PRIMARY KEY,
    wf_id                   TEXT NOT NULL REFERENCES workflows(id) ON DELETE CASCADE,
    display_name            TEXT NOT NULL,
    kind                    TEXT NOT NULL,
    adapter                 TEXT NOT NULL DEFAULT '',
    host                    TEXT NOT NULL DEFAULT 'local',
    workdir                 TEXT NOT NULL DEFAULT '',
    context_mode            TEXT NOT NULL DEFAULT 'fresh',
    session_id              TEXT NOT NULL DEFAULT '',
    locks_json              TEXT NOT NULL DEFAULT '[]',
    expected_artifacts_json TEXT NOT NULL DEFAULT '[]',
    instruction_template    TEXT NOT NULL DEFAULT '',
    timeout_sec             INTEGER NOT NULL DEFAULT 1800,
    notify_master           INTEGER NOT NULL DEFAULT 0,
    status                  TEXT NOT NULL DEFAULT 'pending',
    current_run_id          TEXT NOT NULL DEFAULT '',
    created_at              INTEGER NOT NULL,
    updated_at              INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_tasks_wf ON tasks(wf_id);

CREATE TABLE IF NOT EXISTS task_edges (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    wf_id         TEXT NOT NULL REFERENCES workflows(id) ON DELETE CASCADE,
    from_task_id  TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    to_task_id    TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    condition     TEXT NOT NULL DEFAULT 'on_pass',
    max_loops     INTEGER NOT NULL DEFAULT 0,
    loop_count    INTEGER NOT NULL DEFAULT 0,
    UNIQUE(wf_id, from_task_id, to_task_id, condition)
);
CREATE INDEX IF NOT EXISTS idx_edges_wf ON task_edges(wf_id);

CREATE TABLE IF NOT EXISTS task_runs (
    id                TEXT PRIMARY KEY,
    wf_id             TEXT NOT NULL REFERENCES workflows(id) ON DELETE CASCADE,
    task_id           TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    attempt_token     TEXT NOT NULL UNIQUE,
    status            TEXT NOT NULL,
    verdict           TEXT NOT NULL DEFAULT '',
    summary           TEXT NOT NULL DEFAULT '',
    prompt_path       TEXT NOT NULL DEFAULT '',
    pty_id            TEXT NOT NULL DEFAULT '',
    human_intervened  INTEGER NOT NULL DEFAULT 0,
    exit_code         INTEGER,
    started_at        INTEGER NOT NULL,
    finished_at       INTEGER
);
CREATE INDEX IF NOT EXISTS idx_runs_task ON task_runs(task_id, started_at DESC);

CREATE TABLE IF NOT EXISTS artifacts (
    id          TEXT PRIMARY KEY,
    wf_id       TEXT NOT NULL REFERENCES workflows(id) ON DELETE CASCADE,
    task_id     TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    run_id      TEXT NOT NULL REFERENCES task_runs(id) ON DELETE CASCADE,
    role        TEXT NOT NULL,
    version     INTEGER NOT NULL DEFAULT 1,
    path        TEXT NOT NULL,
    sha256      TEXT NOT NULL DEFAULT '',
    created_at  INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_artifacts_wf ON artifacts(wf_id, role, version DESC);

CREATE TABLE IF NOT EXISTS resource_locks (
    lock_key       TEXT PRIMARY KEY,
    holder_wf_id   TEXT NOT NULL,
    holder_task_id TEXT NOT NULL,
    holder_run_id  TEXT NOT NULL,
    acquired_at    INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS decisions (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    wf_id       TEXT NOT NULL REFERENCES workflows(id) ON DELETE CASCADE,
    content     TEXT NOT NULL,
    active      INTEGER NOT NULL DEFAULT 1,
    created_at  INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_decisions_wf ON decisions(wf_id, active);

CREATE TABLE IF NOT EXISTS events (
    seq          INTEGER PRIMARY KEY AUTOINCREMENT,
    wf_id        TEXT NOT NULL,
    task_id      TEXT NOT NULL DEFAULT '',
    event_type   TEXT NOT NULL,
    payload_json TEXT NOT NULL,
    created_at   INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_events_wf_seq ON events(wf_id, seq);

CREATE TABLE IF NOT EXISTS master_inbox (
    id                  INTEGER PRIMARY KEY AUTOINCREMENT,
    wf_id               TEXT NOT NULL REFERENCES workflows(id) ON DELETE CASCADE,
    task_id             TEXT NOT NULL DEFAULT '',
    event_type          TEXT NOT NULL,
    summary             TEXT NOT NULL,
    artifact_paths_json TEXT NOT NULL DEFAULT '[]',
    status              TEXT NOT NULL DEFAULT 'pending',
    created_at          INTEGER NOT NULL,
    delivered_at        INTEGER
);
CREATE INDEX IF NOT EXISTS idx_master_inbox_wf_status ON master_inbox(wf_id, status, id);
