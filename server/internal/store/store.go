// Package store is the AGPL server's SQLite persistence layer.
//
// It opens a pure-Go SQLite database (modernc.org/sqlite, no CGO, so the server
// cross-compiles to arm64), runs embedded migrations on startup, and exposes
// repository methods the ingest endpoint, rule engine, and dashboard build on.
//
// The store persists per-agent state: agents and their last report time, backup
// groups with their learned cadence and server-owned rule state, datastore
// usage, failed PBS tasks, and a short size history per group for anomaly
// detection.
//
// Time convention: every timestamp column holds an RFC3339 string in UTC, the
// same format the wire report uses, so values round-trip without reinterpretation.
// Callers that pass time.Time values have them formatted here; raw-string columns
// (last_snapshot_at, snapshot_at, endtime, estimated_full_at) are stored verbatim
// because they already arrive as RFC3339 strings from PBS via the report.
package store

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// ErrNotFound is returned by lookups when no matching row exists.
var ErrNotFound = errors.New("store: not found")

// sizeHistoryKeep is how many size samples to retain per group. Anything older
// is pruned on append so the table stays small; the size-anomaly rule only needs
// a recent window to compute a median.
const sizeHistoryKeep = 20

// Store is a handle to the SQLite database. It is safe for concurrent use: the
// underlying *sql.DB pools connections and WAL mode plus busy_timeout handle
// writer contention.
type Store struct {
	db *sql.DB
}

// Agent is a registered agent, its last-seen report time, and its latest PBS
// reachability snapshot.
type Agent struct {
	ID           int64
	Name         sql.NullString
	TokenHash    string
	CreatedAt    string
	LastReportAt sql.NullString
	PBSReachable sql.NullBool
	PBSError     sql.NullString
	PBSCheckedAt sql.NullString
}

// Alert is a stateful alert tracked for an agent, keyed by (AgentID, Kind, Subject).
type Alert struct {
	ID            int64
	AgentID       int64
	Kind          string
	Subject       string
	State         string
	Severity      string
	Message       sql.NullString
	FirstSeen     string
	LastSeen      string
	LastNotified  sql.NullString
	ResolvedAt    sql.NullString
	NotifiedCount int64
}

// Group is one backup group's stored state. The agent-reported fields are set by
// UpsertGroup; the rule-engine-owned fields (State, StateSince, PinnedIntervalSec)
// are written only by SetGroupState / SetGroupPinnedInterval and are never
// clobbered by an upsert.
type Group struct {
	ID                  int64
	AgentID             int64
	Datastore           string
	Namespace           string
	BackupType          string
	BackupID            string
	LastSnapshotAt      sql.NullString
	LastSnapshotSize    sql.NullInt64
	LastVerifyState     sql.NullString
	LastVerifyAt        sql.NullString
	RecentIntervalsJSON sql.NullString
	SnapshotCount       sql.NullInt64
	PrevSnapshotCount   sql.NullInt64
	PinnedIntervalSec   sql.NullInt64
	State               sql.NullString
	StateSince          sql.NullString
	UpdatedAt           string
}

// Datastore is one PBS datastore's stored usage snapshot.
type Datastore struct {
	ID              int64
	AgentID         int64
	Name            string
	UsedBytes       sql.NullInt64
	TotalBytes      sql.NullInt64
	EstimatedFullAt sql.NullString
	UpdatedAt       string
}

// DiskSample is one point in a datastore's usage time series, used to project
// an estimated-full date server-side.
type DiskSample struct {
	ID            int64
	AgentID       int64
	DatastoreName string
	UsedBytes     int64
	TotalBytes    int64
	SampledAt     string // RFC3339 UTC
}

// FailedTask is a PBS task that ended in error, deduplicated by UPID.
type FailedTask struct {
	ID      int64
	AgentID int64
	UPID    string
	Type    sql.NullString
	Status  sql.NullString
	EndTime sql.NullString
	SeenAt  string
}

// Open opens (creating if needed) the SQLite database at dbPath, enables WAL and
// a busy timeout, and applies any pending embedded migrations. It is idempotent:
// calling Open on an already-migrated database is a no-op beyond opening it.
func Open(ctx context.Context, dbPath string) (*Store, error) {
	// Pragmas are set in the DSN so they apply to every pooled connection, not
	// just the one that happens to run them after open. foreign_keys(on) makes
	// the REFERENCES constraints actually enforced (SQLite ignores them by
	// default), so a bad agent_id/group_id can't orphan a row.
	dsn := fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(on)", dbPath)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("store: open: %w", err)
	}

	// Serialize all access onto a single connection. Under WAL, SQLite still
	// permits only one writer at a time; an unbounded database/sql pool would let
	// concurrent HTTP ingest handlers race for the write lock and fail with
	// SQLITE_BUSY after busy_timeout. One connection removes that failure mode
	// entirely. At homelab scale the throughput cost is irrelevant, and it also
	// guarantees DSN pragmas (foreign_keys especially) hold for every statement.
	db.SetMaxOpenConns(1)

	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("store: ping: %w", err)
	}

	s := &Store{db: db}
	if err := s.verifyPragmas(ctx); err != nil {
		db.Close()
		return nil, err
	}
	if err := s.migrate(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// Close closes the underlying database.
func (s *Store) Close() error { return s.db.Close() }

// verifyPragmas confirms the DSN pragmas actually took effect, failing loudly
// rather than silently running without WAL.
func (s *Store) verifyPragmas(ctx context.Context) error {
	var mode string
	if err := s.db.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode); err != nil {
		return fmt.Errorf("store: read journal_mode: %w", err)
	}
	if !strings.EqualFold(mode, "wal") {
		return fmt.Errorf("store: journal_mode is %q, want wal", mode)
	}
	var timeout int
	if err := s.db.QueryRowContext(ctx, "PRAGMA busy_timeout").Scan(&timeout); err != nil {
		return fmt.Errorf("store: read busy_timeout: %w", err)
	}
	if timeout != 5000 {
		return fmt.Errorf("store: busy_timeout is %d, want 5000", timeout)
	}
	var fk int
	if err := s.db.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&fk); err != nil {
		return fmt.Errorf("store: read foreign_keys: %w", err)
	}
	if fk != 1 {
		return fmt.Errorf("store: foreign_keys is %d, want 1", fk)
	}
	return nil
}

// migrate applies every embedded migration whose version is not yet recorded in
// schema_migrations, each in its own transaction so a failure cannot half-apply.
func (s *Store) migrate(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version    INTEGER PRIMARY KEY,
		applied_at TEXT
	)`); err != nil {
		return fmt.Errorf("store: ensure schema_migrations: %w", err)
	}

	applied := map[int]bool{}
	rows, err := s.db.QueryContext(ctx, "SELECT version FROM schema_migrations")
	if err != nil {
		return fmt.Errorf("store: read schema_migrations: %w", err)
	}
	for rows.Next() {
		var v int
		if err := rows.Scan(&v); err != nil {
			rows.Close()
			return fmt.Errorf("store: scan schema_migrations: %w", err)
		}
		applied[v] = true
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	files, err := migrationFiles()
	if err != nil {
		return err
	}
	for _, f := range files {
		if applied[f.version] {
			continue
		}
		body, err := fs.ReadFile(migrationsFS, f.path)
		if err != nil {
			return fmt.Errorf("store: read migration %s: %w", f.path, err)
		}
		if err := s.applyMigration(ctx, f.version, string(body)); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) applyMigration(ctx context.Context, version int, body string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin migration %d: %w", version, err)
	}
	if _, err := tx.ExecContext(ctx, body); err != nil {
		tx.Rollback()
		return fmt.Errorf("store: apply migration %d: %w", version, err)
	}
	if _, err := tx.ExecContext(ctx,
		"INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)",
		version, nowRFC3339(),
	); err != nil {
		tx.Rollback()
		return fmt.Errorf("store: record migration %d: %w", version, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit migration %d: %w", version, err)
	}
	return nil
}

type migration struct {
	version int
	path    string
}

// migrationFiles lists embedded migrations in ascending version order. Each file
// is named NNN_description.sql; the numeric prefix is the version.
func migrationFiles() ([]migration, error) {
	entries, err := fs.ReadDir(migrationsFS, "migrations")
	if err != nil {
		return nil, fmt.Errorf("store: list migrations: %w", err)
	}
	out := make([]migration, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".sql") {
			continue
		}
		prefix, _, ok := strings.Cut(e.Name(), "_")
		if !ok {
			return nil, fmt.Errorf("store: migration %q lacks NNN_ prefix", e.Name())
		}
		var v int
		if _, err := fmt.Sscanf(prefix, "%d", &v); err != nil {
			return nil, fmt.Errorf("store: migration %q has non-numeric prefix: %w", e.Name(), err)
		}
		out = append(out, migration{version: v, path: "migrations/" + e.Name()})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].version < out[j].version })
	return out, nil
}

// --- agents ---

// AddAgent inserts an agent and returns its id. name may be empty.
func (s *Store) AddAgent(ctx context.Context, name, tokenHash string) (int64, error) {
	var nameVal sql.NullString
	if name != "" {
		nameVal = sql.NullString{String: name, Valid: true}
	}
	res, err := s.db.ExecContext(ctx,
		"INSERT INTO agents (name, token_hash, created_at) VALUES (?, ?, ?)",
		nameVal, tokenHash, nowRFC3339(),
	)
	if err != nil {
		return 0, fmt.Errorf("store: add agent: %w", err)
	}
	return res.LastInsertId()
}

const agentColumns = `id, name, token_hash, created_at, last_report_at, pbs_reachable, pbs_error, pbs_checked_at`

func scanAgent(sc interface{ Scan(...any) error }) (Agent, error) {
	var a Agent
	err := sc.Scan(
		&a.ID, &a.Name, &a.TokenHash, &a.CreatedAt, &a.LastReportAt,
		&a.PBSReachable, &a.PBSError, &a.PBSCheckedAt,
	)
	return a, err
}

func (s *Store) queryAgents(ctx context.Context, op, query string, args ...any) ([]Agent, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: %s: %w", op, err)
	}
	defer rows.Close()
	var out []Agent
	for rows.Next() {
		a, err := scanAgent(rows)
		if err != nil {
			return nil, fmt.Errorf("store: scan agent: %w", err)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// AgentByTokenHash looks up an agent by its token hash. It returns ErrNotFound
// when no agent matches.
func (s *Store) AgentByTokenHash(ctx context.Context, tokenHash string) (Agent, error) {
	a, err := scanAgent(s.db.QueryRowContext(ctx,
		"SELECT "+agentColumns+" FROM agents WHERE token_hash = ?",
		tokenHash,
	))
	if errors.Is(err, sql.ErrNoRows) {
		return Agent{}, ErrNotFound
	}
	if err != nil {
		return Agent{}, fmt.Errorf("store: agent by token hash: %w", err)
	}
	return a, nil
}

// TouchAgentReport records that the agent sent a report at the given time.
func (s *Store) TouchAgentReport(ctx context.Context, agentID int64, at time.Time) error {
	_, err := s.db.ExecContext(ctx,
		"UPDATE agents SET last_report_at = ? WHERE id = ?",
		toRFC3339(at), agentID,
	)
	if err != nil {
		return fmt.Errorf("store: touch agent report: %w", err)
	}
	return nil
}

// UpsertAgentPBS records the agent's last PBS reachability snapshot.
func (s *Store) UpsertAgentPBS(ctx context.Context, agentID int64, reachable bool, errMsg string, at time.Time) error {
	var errVal sql.NullString
	if errMsg != "" {
		errVal = sql.NullString{String: errMsg, Valid: true}
	}
	_, err := s.db.ExecContext(ctx,
		"UPDATE agents SET pbs_reachable = ?, pbs_error = ?, pbs_checked_at = ? WHERE id = ?",
		reachable, errVal, toRFC3339(at), agentID,
	)
	if err != nil {
		return fmt.Errorf("store: upsert agent pbs: %w", err)
	}
	return nil
}

// ListAgents returns all agents ordered by id.
func (s *Store) ListAgents(ctx context.Context) ([]Agent, error) {
	return s.queryAgents(ctx, "list agents", "SELECT "+agentColumns+" FROM agents ORDER BY id")
}

// AgentsStaleSince returns agents whose last_report_at is NULL or older than cutoff.
func (s *Store) AgentsStaleSince(ctx context.Context, cutoff time.Time) ([]Agent, error) {
	return s.queryAgents(ctx, "agents stale since",
		"SELECT "+agentColumns+" FROM agents WHERE last_report_at IS NULL OR last_report_at < ? ORDER BY id",
		toRFC3339(cutoff),
	)
}

// --- groups ---

// UpsertGroup inserts or updates a group by its (agent, datastore, namespace,
// type, id) unique key and returns the group's id. On conflict it updates only
// the agent-reported columns and updated_at; the rule-engine-owned columns
// (state, state_since, pinned_interval_sec) are deliberately left untouched so a
// report never wipes computed state.
func (s *Store) UpsertGroup(ctx context.Context, g Group) (int64, error) {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO "groups" (
			agent_id, datastore, namespace, backup_type, backup_id,
			last_snapshot_at, last_snapshot_size, last_verify_state, last_verify_at,
			recent_intervals_json, snapshot_count, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(agent_id, datastore, namespace, backup_type, backup_id) DO UPDATE SET
			last_snapshot_at      = excluded.last_snapshot_at,
			last_snapshot_size    = excluded.last_snapshot_size,
			last_verify_state     = excluded.last_verify_state,
			last_verify_at        = excluded.last_verify_at,
			recent_intervals_json = excluded.recent_intervals_json,
			prev_snapshot_count   = snapshot_count,
			snapshot_count        = excluded.snapshot_count,
			updated_at            = excluded.updated_at
	`,
		g.AgentID, g.Datastore, g.Namespace, g.BackupType, g.BackupID,
		g.LastSnapshotAt, g.LastSnapshotSize, g.LastVerifyState, g.LastVerifyAt,
		g.RecentIntervalsJSON, g.SnapshotCount, nowRFC3339(),
	)
	if err != nil {
		return 0, fmt.Errorf("store: upsert group: %w", err)
	}

	var id int64
	err = s.db.QueryRowContext(ctx, `
		SELECT id FROM "groups"
		WHERE agent_id = ? AND datastore = ? AND namespace = ? AND backup_type = ? AND backup_id = ?`,
		g.AgentID, g.Datastore, g.Namespace, g.BackupType, g.BackupID,
	).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("store: upsert group lookup id: %w", err)
	}
	return id, nil
}

// SetGroupState writes the rule-engine-computed state and the time it became
// that state. Only the rule engine calls this.
func (s *Store) SetGroupState(ctx context.Context, groupID int64, state string, stateSince time.Time) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE "groups" SET state = ?, state_since = ? WHERE id = ?`,
		state, toRFC3339(stateSince), groupID,
	)
	if err != nil {
		return fmt.Errorf("store: set group state: %w", err)
	}
	return nil
}

// SetGroupPinnedInterval sets (or clears, when sec is nil) the manual cadence
// override for a group.
func (s *Store) SetGroupPinnedInterval(ctx context.Context, groupID int64, sec *int64) error {
	var val sql.NullInt64
	if sec != nil {
		val = sql.NullInt64{Int64: *sec, Valid: true}
	}
	_, err := s.db.ExecContext(ctx,
		`UPDATE "groups" SET pinned_interval_sec = ? WHERE id = ?`,
		val, groupID,
	)
	if err != nil {
		return fmt.Errorf("store: set group pinned interval: %w", err)
	}
	return nil
}

const groupColumns = `id, agent_id, datastore, namespace, backup_type, backup_id,
	last_snapshot_at, last_snapshot_size, last_verify_state, last_verify_at,
	recent_intervals_json, snapshot_count, prev_snapshot_count, pinned_interval_sec, state, state_since, updated_at`

func scanGroup(rows *sql.Rows) (Group, error) {
	var g Group
	err := rows.Scan(
		&g.ID, &g.AgentID, &g.Datastore, &g.Namespace, &g.BackupType, &g.BackupID,
		&g.LastSnapshotAt, &g.LastSnapshotSize, &g.LastVerifyState, &g.LastVerifyAt,
		&g.RecentIntervalsJSON, &g.SnapshotCount, &g.PrevSnapshotCount, &g.PinnedIntervalSec, &g.State, &g.StateSince, &g.UpdatedAt,
	)
	return g, err
}

// ListGroups returns every group ordered by id.
func (s *Store) ListGroups(ctx context.Context) ([]Group, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+groupColumns+` FROM "groups" ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("store: list groups: %w", err)
	}
	defer rows.Close()
	var out []Group
	for rows.Next() {
		g, err := scanGroup(rows)
		if err != nil {
			return nil, fmt.Errorf("store: scan group: %w", err)
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// ListGroupsByAgent returns the groups belonging to one agent, ordered by id.
func (s *Store) ListGroupsByAgent(ctx context.Context, agentID int64) ([]Group, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+groupColumns+` FROM "groups" WHERE agent_id = ? ORDER BY id`, agentID)
	if err != nil {
		return nil, fmt.Errorf("store: list groups by agent: %w", err)
	}
	defer rows.Close()
	var out []Group
	for rows.Next() {
		g, err := scanGroup(rows)
		if err != nil {
			return nil, fmt.Errorf("store: scan group: %w", err)
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// --- datastores ---

// UpsertDatastore inserts or updates a datastore by its (agent, name) unique key.
func (s *Store) UpsertDatastore(ctx context.Context, d Datastore) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO datastores (agent_id, name, used_bytes, total_bytes, estimated_full_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(agent_id, name) DO UPDATE SET
			used_bytes        = excluded.used_bytes,
			total_bytes       = excluded.total_bytes,
			estimated_full_at = excluded.estimated_full_at,
			updated_at        = excluded.updated_at
	`,
		d.AgentID, d.Name, d.UsedBytes, d.TotalBytes, d.EstimatedFullAt, nowRFC3339(),
	)
	if err != nil {
		return fmt.Errorf("store: upsert datastore: %w", err)
	}
	return nil
}

// ListDatastores returns every datastore ordered by id.
func (s *Store) ListDatastores(ctx context.Context) ([]Datastore, error) {
	rows, err := s.db.QueryContext(ctx,
		"SELECT id, agent_id, name, used_bytes, total_bytes, estimated_full_at, updated_at FROM datastores ORDER BY id",
	)
	if err != nil {
		return nil, fmt.Errorf("store: list datastores: %w", err)
	}
	defer rows.Close()
	var out []Datastore
	for rows.Next() {
		var d Datastore
		if err := rows.Scan(&d.ID, &d.AgentID, &d.Name, &d.UsedBytes, &d.TotalBytes, &d.EstimatedFullAt, &d.UpdatedAt); err != nil {
			return nil, fmt.Errorf("store: scan datastore: %w", err)
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// --- disk samples ---

// AppendDiskSample records one datastore usage point. An empty SampledAt is
// filled with the current UTC time.
func (s *Store) AppendDiskSample(ctx context.Context, sample DiskSample) error {
	at := sample.SampledAt
	if at == "" {
		at = nowRFC3339()
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO disk_samples (agent_id, datastore_name, used_bytes, total_bytes, sampled_at)
		VALUES (?, ?, ?, ?, ?)`,
		sample.AgentID, sample.DatastoreName, sample.UsedBytes, sample.TotalBytes, at,
	)
	if err != nil {
		return fmt.Errorf("store: append disk sample: %w", err)
	}
	return nil
}

// ListDiskSamples returns a datastore's samples at or after since, oldest first.
func (s *Store) ListDiskSamples(ctx context.Context, agentID int64, name string, since time.Time) ([]DiskSample, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, agent_id, datastore_name, used_bytes, total_bytes, sampled_at
		FROM disk_samples
		WHERE agent_id = ? AND datastore_name = ? AND sampled_at >= ?
		ORDER BY sampled_at`,
		agentID, name, toRFC3339(since),
	)
	if err != nil {
		return nil, fmt.Errorf("store: list disk samples: %w", err)
	}
	defer rows.Close()
	var out []DiskSample
	for rows.Next() {
		var d DiskSample
		if err := rows.Scan(&d.ID, &d.AgentID, &d.DatastoreName, &d.UsedBytes, &d.TotalBytes, &d.SampledAt); err != nil {
			return nil, fmt.Errorf("store: scan disk sample: %w", err)
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// PruneDiskSamples deletes samples older than before and returns how many rows
// it removed, bounding the time series' growth.
func (s *Store) PruneDiskSamples(ctx context.Context, before time.Time) (int64, error) {
	res, err := s.db.ExecContext(ctx,
		"DELETE FROM disk_samples WHERE sampled_at < ?", toRFC3339(before),
	)
	if err != nil {
		return 0, fmt.Errorf("store: prune disk samples: %w", err)
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// --- failed tasks ---

// RecordFailedTask records a failed PBS task, deduplicated by UPID. A repeat of
// the same UPID updates seen_at so the dashboard can show it was observed again.
func (s *Store) RecordFailedTask(ctx context.Context, ft FailedTask) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO failed_tasks (agent_id, upid, type, status, endtime, seen_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(upid) DO UPDATE SET seen_at = excluded.seen_at
	`,
		ft.AgentID, ft.UPID, ft.Type, ft.Status, ft.EndTime, nowRFC3339(),
	)
	if err != nil {
		return fmt.Errorf("store: record failed task: %w", err)
	}
	return nil
}

// ListFailedTasks returns every failed task ordered by id.
func (s *Store) ListFailedTasks(ctx context.Context) ([]FailedTask, error) {
	rows, err := s.db.QueryContext(ctx,
		"SELECT id, agent_id, upid, type, status, endtime, seen_at FROM failed_tasks ORDER BY id",
	)
	if err != nil {
		return nil, fmt.Errorf("store: list failed tasks: %w", err)
	}
	defer rows.Close()
	var out []FailedTask
	for rows.Next() {
		var ft FailedTask
		if err := rows.Scan(&ft.ID, &ft.AgentID, &ft.UPID, &ft.Type, &ft.Status, &ft.EndTime, &ft.SeenAt); err != nil {
			return nil, fmt.Errorf("store: scan failed task: %w", err)
		}
		out = append(out, ft)
	}
	return out, rows.Err()
}

// --- size history ---

// AppendSizeHistory records one snapshot size sample for a group and prunes the
// group's history back to the most recent sizeHistoryKeep rows. snapshotAt is an
// RFC3339 string (empty allowed).
func (s *Store) AppendSizeHistory(ctx context.Context, groupID int64, snapshotAt string, sizeBytes int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin append size history: %w", err)
	}
	defer tx.Rollback()

	var at sql.NullString
	if snapshotAt != "" {
		at = sql.NullString{String: snapshotAt, Valid: true}
	}
	if _, err := tx.ExecContext(ctx,
		"INSERT INTO group_size_history (group_id, snapshot_at, size_bytes) VALUES (?, ?, ?)",
		groupID, at, sizeBytes,
	); err != nil {
		return fmt.Errorf("store: insert size history: %w", err)
	}
	// Prune: keep only the newest sizeHistoryKeep rows (by id) for this group.
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM group_size_history
		WHERE group_id = ? AND id NOT IN (
			SELECT id FROM group_size_history WHERE group_id = ? ORDER BY id DESC LIMIT ?
		)`,
		groupID, groupID, sizeHistoryKeep,
	); err != nil {
		return fmt.Errorf("store: prune size history: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit append size history: %w", err)
	}
	return nil
}

// RecentSizes returns up to limit size samples for a group, newest first.
func (s *Store) RecentSizes(ctx context.Context, groupID int64, limit int) ([]int64, error) {
	rows, err := s.db.QueryContext(ctx,
		"SELECT size_bytes FROM group_size_history WHERE group_id = ? ORDER BY id DESC LIMIT ?",
		groupID, limit,
	)
	if err != nil {
		return nil, fmt.Errorf("store: recent sizes: %w", err)
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var sz int64
		if err := rows.Scan(&sz); err != nil {
			return nil, fmt.Errorf("store: scan size: %w", err)
		}
		out = append(out, sz)
	}
	return out, rows.Err()
}

// --- alerts ---

const alertColumns = `id, agent_id, kind, subject, state, severity, message,
	first_seen, last_seen, last_notified, resolved_at, notified_count`

func scanAlert(sc interface{ Scan(...any) error }) (Alert, error) {
	var a Alert
	err := sc.Scan(
		&a.ID, &a.AgentID, &a.Kind, &a.Subject, &a.State, &a.Severity, &a.Message,
		&a.FirstSeen, &a.LastSeen, &a.LastNotified, &a.ResolvedAt, &a.NotifiedCount,
	)
	return a, err
}

// GetAlert returns the alert for (agentID, kind, subject) or ErrNotFound.
func (s *Store) GetAlert(ctx context.Context, agentID int64, kind, subject string) (Alert, error) {
	a, err := scanAlert(s.db.QueryRowContext(ctx,
		"SELECT "+alertColumns+" FROM alerts WHERE agent_id = ? AND kind = ? AND subject = ?",
		agentID, kind, subject,
	))
	if errors.Is(err, sql.ErrNoRows) {
		return Alert{}, ErrNotFound
	}
	if err != nil {
		return Alert{}, fmt.Errorf("store: get alert: %w", err)
	}
	return a, nil
}

// UpsertAlert inserts or updates by the (agent_id, kind, subject) unique key
// and returns the row id. On conflict, it updates state, severity, message,
// last_seen, last_notified, resolved_at, and notified_count, preserving first_seen.
func (s *Store) UpsertAlert(ctx context.Context, a Alert) (int64, error) {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO alerts (
			agent_id, kind, subject, state, severity, message,
			first_seen, last_seen, last_notified, resolved_at, notified_count
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(agent_id, kind, subject) DO UPDATE SET
			state          = excluded.state,
			severity       = excluded.severity,
			message        = excluded.message,
			last_seen      = excluded.last_seen,
			last_notified  = excluded.last_notified,
			resolved_at    = excluded.resolved_at,
			notified_count = excluded.notified_count
	`,
		a.AgentID, a.Kind, a.Subject, a.State, a.Severity, a.Message,
		a.FirstSeen, a.LastSeen, a.LastNotified, a.ResolvedAt, a.NotifiedCount,
	)
	if err != nil {
		return 0, fmt.Errorf("store: upsert alert: %w", err)
	}

	var id int64
	err = s.db.QueryRowContext(ctx,
		"SELECT id FROM alerts WHERE agent_id = ? AND kind = ? AND subject = ?",
		a.AgentID, a.Kind, a.Subject,
	).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("store: upsert alert lookup id: %w", err)
	}
	return id, nil
}

// ListFiringAlerts returns all alerts whose state = 'firing', newest-first by id.
func (s *Store) ListFiringAlerts(ctx context.Context) ([]Alert, error) {
	rows, err := s.db.QueryContext(ctx,
		"SELECT "+alertColumns+" FROM alerts WHERE state = 'firing' ORDER BY id DESC",
	)
	if err != nil {
		return nil, fmt.Errorf("store: list firing alerts: %w", err)
	}
	defer rows.Close()
	var out []Alert
	for rows.Next() {
		a, err := scanAlert(rows)
		if err != nil {
			return nil, fmt.Errorf("store: scan alert: %w", err)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// ResolveAlert marks an alert resolved at the given time.
func (s *Store) ResolveAlert(ctx context.Context, id int64, at time.Time) error {
	_, err := s.db.ExecContext(ctx,
		"UPDATE alerts SET state = 'resolved', resolved_at = ? WHERE id = ?",
		toRFC3339(at), id,
	)
	if err != nil {
		return fmt.Errorf("store: resolve alert: %w", err)
	}
	return nil
}

// --- helpers ---

func nowRFC3339() string { return toRFC3339(time.Now()) }

func toRFC3339(t time.Time) string { return t.UTC().Format(time.RFC3339) }
