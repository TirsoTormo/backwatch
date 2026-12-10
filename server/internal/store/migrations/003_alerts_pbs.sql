-- Track each agent's last PBS reachability snapshot and persist alert state
-- (firing/resolved, timestamps, notification counters) across evaluations.

ALTER TABLE agents ADD COLUMN pbs_reachable  INTEGER;
ALTER TABLE agents ADD COLUMN pbs_error      TEXT;
ALTER TABLE agents ADD COLUMN pbs_checked_at TEXT;

CREATE TABLE alerts (
    id             INTEGER PRIMARY KEY AUTOINCREMENT,
    agent_id       INTEGER NOT NULL REFERENCES agents(id),
    kind           TEXT NOT NULL,
    subject        TEXT NOT NULL,          -- group label / datastore name / "" for agent-level
    state          TEXT NOT NULL,          -- "firing" | "resolved"
    severity       TEXT NOT NULL,
    message        TEXT,
    first_seen     TEXT NOT NULL,          -- RFC3339 UTC
    last_seen      TEXT NOT NULL,
    last_notified  TEXT,
    resolved_at    TEXT,
    notified_count INTEGER NOT NULL DEFAULT 0,
    UNIQUE(agent_id, kind, subject)
);

CREATE INDEX idx_alerts_agent ON alerts(agent_id);
