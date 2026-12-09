-- Initial schema for the Backwatch server store.
--
-- All timestamp columns hold RFC3339 UTC strings (same format as the wire
-- report), never native SQLite datetimes, so values round-trip losslessly
-- between the agent report, the DB, and the dashboard.
--
-- "groups" is quoted throughout because GROUP is a SQL keyword.

CREATE TABLE agents (
    id             INTEGER PRIMARY KEY AUTOINCREMENT,
    name           TEXT,
    token_hash     TEXT NOT NULL UNIQUE,
    created_at     TEXT NOT NULL,
    last_report_at TEXT
);

CREATE TABLE "groups" (
    id                    INTEGER PRIMARY KEY AUTOINCREMENT,
    agent_id              INTEGER NOT NULL REFERENCES agents(id),
    datastore             TEXT NOT NULL,
    namespace             TEXT NOT NULL,
    backup_type           TEXT NOT NULL,
    backup_id             TEXT NOT NULL,
    last_snapshot_at      TEXT,
    last_snapshot_size    INTEGER,
    last_verify_state     TEXT,
    last_verify_at        TEXT,
    recent_intervals_json TEXT,
    snapshot_count        INTEGER,
    pinned_interval_sec   INTEGER,
    state                 TEXT,
    state_since           TEXT,
    updated_at            TEXT NOT NULL,
    UNIQUE(agent_id, datastore, namespace, backup_type, backup_id)
);

CREATE TABLE datastores (
    id                INTEGER PRIMARY KEY AUTOINCREMENT,
    agent_id          INTEGER NOT NULL REFERENCES agents(id),
    name              TEXT NOT NULL,
    used_bytes        INTEGER,
    total_bytes       INTEGER,
    estimated_full_at TEXT,
    updated_at        TEXT NOT NULL,
    UNIQUE(agent_id, name)
);

CREATE TABLE failed_tasks (
    id       INTEGER PRIMARY KEY AUTOINCREMENT,
    agent_id INTEGER NOT NULL REFERENCES agents(id),
    upid     TEXT NOT NULL UNIQUE,
    type     TEXT,
    status   TEXT,
    endtime  TEXT,
    seen_at  TEXT NOT NULL
);

CREATE TABLE group_size_history (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    group_id    INTEGER NOT NULL REFERENCES "groups"(id),
    snapshot_at TEXT,
    size_bytes  INTEGER
);

CREATE INDEX idx_group_size_history_group ON group_size_history(group_id, id);
