package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func openTemp(t *testing.T) *Store {
	t.Helper()
	path := filepath.Join(t.TempDir(), "backwatch.db")
	s, err := Open(context.Background(), path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestOpenIdempotent(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "backwatch.db")

	s1, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("first Open: %v", err)
	}
	// Put a row in so we can confirm the second Open does not reset the schema.
	if _, err := s1.AddAgent(ctx, "a1", "hash1"); err != nil {
		t.Fatalf("AddAgent: %v", err)
	}
	if err := s1.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	s2, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("second Open (should be a no-op): %v", err)
	}
	defer s2.Close()

	agents, err := s2.ListAgents(ctx)
	if err != nil {
		t.Fatalf("ListAgents: %v", err)
	}
	if len(agents) != 1 {
		t.Fatalf("after re-open got %d agents, want 1 (migrations must be idempotent)", len(agents))
	}

	// Each migration version recorded once, not re-applied.
	files, err := migrationFiles()
	if err != nil {
		t.Fatalf("migrationFiles: %v", err)
	}
	var count int
	if err := s2.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM schema_migrations").Scan(&count); err != nil {
		t.Fatalf("count migrations: %v", err)
	}
	if count != len(files) {
		t.Fatalf("schema_migrations has %d rows, want %d", count, len(files))
	}
}

func TestPragmas(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	var mode string
	if err := s.db.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode); err != nil {
		t.Fatalf("journal_mode: %v", err)
	}
	if mode != "wal" {
		t.Fatalf("journal_mode = %q, want wal", mode)
	}
}

func TestAgentRoundTrip(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()

	id, err := s.AddAgent(ctx, "homelab", "tok-hash")
	if err != nil {
		t.Fatalf("AddAgent: %v", err)
	}

	a, err := s.AgentByTokenHash(ctx, "tok-hash")
	if err != nil {
		t.Fatalf("AgentByTokenHash: %v", err)
	}
	if a.ID != id {
		t.Fatalf("id = %d, want %d", a.ID, id)
	}
	if !a.Name.Valid || a.Name.String != "homelab" {
		t.Fatalf("name = %+v, want homelab", a.Name)
	}
	if a.LastReportAt.Valid {
		t.Fatalf("last_report_at should be null before any report")
	}

	if _, err := s.AgentByTokenHash(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown token err = %v, want ErrNotFound", err)
	}
}

func TestTouchAgentReport(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	id, err := s.AddAgent(ctx, "", "h")
	if err != nil {
		t.Fatalf("AddAgent: %v", err)
	}

	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	if err := s.TouchAgentReport(ctx, id, now); err != nil {
		t.Fatalf("TouchAgentReport: %v", err)
	}

	agents, err := s.ListAgents(ctx)
	if err != nil {
		t.Fatalf("ListAgents: %v", err)
	}
	if len(agents) != 1 {
		t.Fatalf("got %d agents, want 1", len(agents))
	}
	if !agents[0].LastReportAt.Valid || agents[0].LastReportAt.String != now.Format(time.RFC3339) {
		t.Fatalf("last_report_at = %+v, want %s", agents[0].LastReportAt, now.Format(time.RFC3339))
	}
}

func TestUpsertGroupUpdatesAndPreservesState(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	agentID, err := s.AddAgent(ctx, "", "h")
	if err != nil {
		t.Fatalf("AddAgent: %v", err)
	}

	base := Group{
		AgentID:          agentID,
		Datastore:        "store0",
		Namespace:        "",
		BackupType:       "vm",
		BackupID:         "100",
		LastSnapshotAt:   sql.NullString{String: "2026-12-01T00:00:00Z", Valid: true},
		LastSnapshotSize: sql.NullInt64{Int64: 1000, Valid: true},
		SnapshotCount:    sql.NullInt64{Int64: 5, Valid: true},
	}

	gid, err := s.UpsertGroup(ctx, base)
	if err != nil {
		t.Fatalf("UpsertGroup insert: %v", err)
	}

	// Rule engine sets state.
	since := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	if err := s.SetGroupState(ctx, gid, "ok", since); err != nil {
		t.Fatalf("SetGroupState: %v", err)
	}
	pinned := int64(3600)
	if err := s.SetGroupPinnedInterval(ctx, gid, &pinned); err != nil {
		t.Fatalf("SetGroupPinnedInterval: %v", err)
	}

	// First insert leaves prev_snapshot_count NULL.
	groups, err := s.ListGroups(ctx)
	if err != nil {
		t.Fatalf("ListGroups initial: %v", err)
	}
	if groups[0].PrevSnapshotCount.Valid {
		t.Fatalf("initial prev_snapshot_count = %+v, want NULL", groups[0].PrevSnapshotCount)
	}

	// Second upsert on the same unique key: agent-reported fields change.
	updated := base
	updated.LastSnapshotAt = sql.NullString{String: "2026-12-05T00:00:00Z", Valid: true}
	updated.LastSnapshotSize = sql.NullInt64{Int64: 2000, Valid: true}
	updated.SnapshotCount = sql.NullInt64{Int64: 6, Valid: true}

	gid2, err := s.UpsertGroup(ctx, updated)
	if err != nil {
		t.Fatalf("UpsertGroup update: %v", err)
	}
	if gid2 != gid {
		t.Fatalf("upsert returned new id %d, want same id %d (no duplicate row)", gid2, gid)
	}

	groups, err = s.ListGroups(ctx)
	if err != nil {
		t.Fatalf("ListGroups: %v", err)
	}
	if len(groups) != 1 {
		t.Fatalf("got %d groups, want 1 (upsert must not duplicate)", len(groups))
	}
	g := groups[0]

	// Agent-reported fields updated, previous snapshot count preserved.
	if g.LastSnapshotAt.String != "2026-12-05T00:00:00Z" {
		t.Fatalf("last_snapshot_at = %q, want updated value", g.LastSnapshotAt.String)
	}
	if g.LastSnapshotSize.Int64 != 2000 {
		t.Fatalf("last_snapshot_size = %d, want 2000", g.LastSnapshotSize.Int64)
	}
	if g.SnapshotCount.Int64 != 6 {
		t.Fatalf("snapshot_count = %d, want 6", g.SnapshotCount.Int64)
	}
	if !g.PrevSnapshotCount.Valid || g.PrevSnapshotCount.Int64 != 5 {
		t.Fatalf("prev_snapshot_count = %+v, want 5", g.PrevSnapshotCount)
	}

	// Rule-engine-owned fields survived the upsert.
	if !g.State.Valid || g.State.String != "ok" {
		t.Fatalf("state = %+v, want ok (upsert must not clobber state)", g.State)
	}
	if !g.StateSince.Valid || g.StateSince.String != since.Format(time.RFC3339) {
		t.Fatalf("state_since = %+v, want %s", g.StateSince, since.Format(time.RFC3339))
	}
	if !g.PinnedIntervalSec.Valid || g.PinnedIntervalSec.Int64 != 3600 {
		t.Fatalf("pinned_interval_sec = %+v, want 3600", g.PinnedIntervalSec)
	}

	// Clearing the pinned interval.
	if err := s.SetGroupPinnedInterval(ctx, gid, nil); err != nil {
		t.Fatalf("clear pinned: %v", err)
	}
	groups, _ = s.ListGroups(ctx)
	if groups[0].PinnedIntervalSec.Valid {
		t.Fatalf("pinned_interval_sec should be null after clear")
	}
}

func TestListGroupsByAgent(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	a1, _ := s.AddAgent(ctx, "a1", "h1")
	a2, _ := s.AddAgent(ctx, "a2", "h2")

	mk := func(agentID int64, id string) Group {
		return Group{AgentID: agentID, Datastore: "d", Namespace: "", BackupType: "vm", BackupID: id}
	}
	s.UpsertGroup(ctx, mk(a1, "100"))
	s.UpsertGroup(ctx, mk(a1, "101"))
	s.UpsertGroup(ctx, mk(a2, "200"))

	g1, err := s.ListGroupsByAgent(ctx, a1)
	if err != nil {
		t.Fatalf("ListGroupsByAgent: %v", err)
	}
	if len(g1) != 2 {
		t.Fatalf("agent1 groups = %d, want 2", len(g1))
	}
}

func TestUpsertDatastore(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	agentID, _ := s.AddAgent(ctx, "", "h")

	d := Datastore{
		AgentID:    agentID,
		Name:       "store0",
		UsedBytes:  sql.NullInt64{Int64: 100, Valid: true},
		TotalBytes: sql.NullInt64{Int64: 1000, Valid: true},
	}
	if err := s.UpsertDatastore(ctx, d); err != nil {
		t.Fatalf("UpsertDatastore insert: %v", err)
	}

	d.UsedBytes = sql.NullInt64{Int64: 500, Valid: true}
	if err := s.UpsertDatastore(ctx, d); err != nil {
		t.Fatalf("UpsertDatastore update: %v", err)
	}

	list, err := s.ListDatastores(ctx)
	if err != nil {
		t.Fatalf("ListDatastores: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("got %d datastores, want 1 (conflict must update)", len(list))
	}
	if list[0].UsedBytes.Int64 != 500 {
		t.Fatalf("used_bytes = %d, want 500", list[0].UsedBytes.Int64)
	}
}

func TestRecordFailedTaskDedupes(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	agentID, _ := s.AddAgent(ctx, "", "h")

	ft := FailedTask{
		AgentID: agentID,
		UPID:    "UPID:pbs:0001",
		Type:    sql.NullString{String: "backup", Valid: true},
		Status:  sql.NullString{String: "error", Valid: true},
	}
	if err := s.RecordFailedTask(ctx, ft); err != nil {
		t.Fatalf("RecordFailedTask: %v", err)
	}
	// Same UPID again: must not create a duplicate row.
	if err := s.RecordFailedTask(ctx, ft); err != nil {
		t.Fatalf("RecordFailedTask repeat: %v", err)
	}

	list, err := s.ListFailedTasks(ctx)
	if err != nil {
		t.Fatalf("ListFailedTasks: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("got %d failed tasks, want 1 (dedupe on upid)", len(list))
	}
}

func TestSizeHistory(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	agentID, _ := s.AddAgent(ctx, "", "h")
	gid, _ := s.UpsertGroup(ctx, Group{AgentID: agentID, Datastore: "d", BackupType: "vm", BackupID: "100"})

	sizes := []int64{10, 20, 30, 40, 50}
	for _, sz := range sizes {
		if err := s.AppendSizeHistory(ctx, gid, "2026-12-01T00:00:00Z", sz); err != nil {
			t.Fatalf("AppendSizeHistory: %v", err)
		}
	}

	// Newest first, respecting limit.
	got, err := s.RecentSizes(ctx, gid, 3)
	if err != nil {
		t.Fatalf("RecentSizes: %v", err)
	}
	want := []int64{50, 40, 30}
	if len(got) != len(want) {
		t.Fatalf("RecentSizes len = %d, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("RecentSizes[%d] = %d, want %d (newest first)", i, got[i], want[i])
		}
	}
}

func TestSizeHistoryPrune(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	agentID, _ := s.AddAgent(ctx, "", "h")
	gid, _ := s.UpsertGroup(ctx, Group{AgentID: agentID, Datastore: "d", BackupType: "vm", BackupID: "100"})

	// Append more than the retention window.
	for i := int64(0); i < sizeHistoryKeep+10; i++ {
		if err := s.AppendSizeHistory(ctx, gid, "", i); err != nil {
			t.Fatalf("AppendSizeHistory: %v", err)
		}
	}
	got, err := s.RecentSizes(ctx, gid, 1000)
	if err != nil {
		t.Fatalf("RecentSizes: %v", err)
	}
	if len(got) != sizeHistoryKeep {
		t.Fatalf("retained %d rows, want %d (pruned)", len(got), sizeHistoryKeep)
	}
	// Newest kept sample should be the last appended value.
	if got[0] != sizeHistoryKeep+9 {
		t.Fatalf("newest size = %d, want %d", got[0], sizeHistoryKeep+9)
	}
}
