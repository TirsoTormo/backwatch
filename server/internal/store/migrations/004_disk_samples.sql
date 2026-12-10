-- Append-only time series of datastore usage, one row per datastore per report
-- (when both used and total are known). The server fits a trend over recent
-- samples to project an estimated-full date, since PBS does not provide one.

CREATE TABLE disk_samples (
    id             INTEGER PRIMARY KEY AUTOINCREMENT,
    agent_id       INTEGER NOT NULL REFERENCES agents(id),
    datastore_name TEXT NOT NULL,
    used_bytes     INTEGER NOT NULL,
    total_bytes    INTEGER NOT NULL,
    sampled_at     TEXT NOT NULL           -- RFC3339 UTC
);

CREATE INDEX idx_disk_samples_lookup ON disk_samples(agent_id, datastore_name, sampled_at);
