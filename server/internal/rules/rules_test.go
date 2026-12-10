package rules_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/TirsoTormo/backwatch/server/internal/rules"
	"github.com/TirsoTormo/backwatch/server/internal/store"
)

func openTestStore(t *testing.T) (*store.Store, int64) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	agentID, err := st.AddAgent(ctx, "pbs-test", "hash-1")
	if err != nil {
		t.Fatalf("AddAgent: %v", err)
	}
	return st, agentID
}

func mustIntervalsJSON(t *testing.T, intervals []int64) sql.NullString {
	t.Helper()
	b, err := json.Marshal(intervals)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	return sql.NullString{String: string(b), Valid: true}
}

func hasCondition(conds []rules.Condition, kind string, sev rules.Severity) (rules.Condition, bool) {
	for _, c := range conds {
		if c.Kind == kind && c.Severity == sev {
			return c, true
		}
	}
	return rules.Condition{}, false
}

func TestDefaults(t *testing.T) {
	st, _ := openTestStore(t)
	e := rules.New(st)
	if e.Store != st {
		t.Fatalf("Store mismatch")
	}
	if e.Margin != 5*time.Minute {
		t.Fatalf("Margin = %v, want 5m", e.Margin)
	}
	if e.VerifyStale != 7*24*time.Hour {
		t.Fatalf("VerifyStale = %v, want 7d", e.VerifyStale)
	}
	if e.DiskHorizon != 14*24*time.Hour {
		t.Fatalf("DiskHorizon = %v, want 14d", e.DiskHorizon)
	}
	if e.DiskUsageFrac != 0.90 {
		t.Fatalf("DiskUsageFrac = %v, want 0.90", e.DiskUsageFrac)
	}
	if e.SizeDropFrac != 0.50 {
		t.Fatalf("SizeDropFrac = %v, want 0.50", e.SizeDropFrac)
	}
	if e.MassDeleteAbs != 10 {
		t.Fatalf("MassDeleteAbs = %d, want 10", e.MassDeleteAbs)
	}
	if e.MassDeleteFrac != 0.50 {
		t.Fatalf("MassDeleteFrac = %v, want 0.50", e.MassDeleteFrac)
	}
}

func TestGroupCadenceAndVerifyConditions(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name           string
		snapshotCount  int64
		intervals      []int64
		pinnedSec      *int64
		age            time.Duration
		verifyState    string
		verifyAge      *time.Duration // nil means LastVerifyAt unset
		wantState      string
		wantConditions []struct {
			kind string
			sev  rules.Severity
		}
	}{
		{
			name:          "1h cadence age 2h10m is failed",
			snapshotCount: 10,
			intervals:     []int64{3600, 3600, 3600, 3600},
			age:           2*time.Hour + 10*time.Minute,
			verifyState:   "ok",
			verifyAge:     ptrDur(24 * time.Hour),
			wantState:     "failed",
			wantConditions: []struct {
				kind string
				sev  rules.Severity
			}{
				{kind: "failed", sev: rules.SeverityCritical},
			},
		},
		{
			name:          "1h cadence age 1h30m is late",
			snapshotCount: 10,
			intervals:     []int64{3600, 3600, 3600},
			age:           90 * time.Minute,
			verifyState:   "ok",
			verifyAge:     ptrDur(2 * time.Hour),
			wantState:     "late",
			wantConditions: []struct {
				kind string
				sev  rules.Severity
			}{
				{kind: "late", sev: rules.SeverityWarning},
			},
		},
		{
			name:          "1h cadence age 30m is ok",
			snapshotCount: 10,
			intervals:     []int64{3600, 3600, 3600},
			age:           30 * time.Minute,
			verifyState:   "ok",
			verifyAge:     ptrDur(2 * time.Hour),
			wantState:     "ok",
		},
		{
			name:          "pinned interval overrides learned cadence",
			snapshotCount: 10,
			intervals:     []int64{86400, 86400, 86400},
			pinnedSec:     ptrInt64(3600),
			age:           2*time.Hour + 10*time.Minute,
			verifyState:   "ok",
			verifyAge:     ptrDur(1 * time.Hour),
			wantState:     "failed",
			wantConditions: []struct {
				kind string
				sev  rules.Severity
			}{
				{kind: "failed", sev: rules.SeverityCritical},
			},
		},
		{
			name:          "new group with fewer than 3 snapshots is learning",
			snapshotCount: 2,
			intervals:     []int64{3600, 3600},
			age:           5 * time.Hour,
			verifyState:   "ok",
			verifyAge:     ptrDur(1 * time.Hour),
			wantState:     "learning",
		},
		{
			name:          "verify_failed produces critical condition",
			snapshotCount: 5,
			intervals:     []int64{3600, 3600, 3600},
			age:           30 * time.Minute,
			verifyState:   "failed",
			verifyAge:     ptrDur(1 * time.Hour),
			wantState:     "ok",
			wantConditions: []struct {
				kind string
				sev  rules.Severity
			}{
				{kind: "verify_failed", sev: rules.SeverityCritical},
			},
		},
		{
			name:          "verify_stale when LastVerifyAt older than 7d",
			snapshotCount: 5,
			intervals:     []int64{3600, 3600, 3600},
			age:           30 * time.Minute,
			verifyState:   "ok",
			verifyAge:     ptrDur(8 * 24 * time.Hour),
			wantState:     "ok",
			wantConditions: []struct {
				kind string
				sev  rules.Severity
			}{
				{kind: "verify_stale", sev: rules.SeverityWarning},
			},
		},
		{
			name:          "verify_stale when never verified and has snapshots",
			snapshotCount: 3,
			intervals:     []int64{3600, 3600},
			age:           30 * time.Minute,
			wantState:     "ok",
			wantConditions: []struct {
				kind string
				sev  rules.Severity
			}{
				{kind: "verify_stale", sev: rules.SeverityWarning},
			},
		},
		{
			name:          "zero snapshots skips verify_stale",
			snapshotCount: 0,
			wantState:     "learning",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			st, agentID := openTestStore(t)
			ctx := context.Background()

			g := store.Group{
				AgentID:       agentID,
				Datastore:     "tank",
				Namespace:     "prod",
				BackupType:    "vm",
				BackupID:      "100",
				SnapshotCount: sql.NullInt64{Int64: tc.snapshotCount, Valid: true},
			}
			if tc.snapshotCount > 0 {
				g.LastSnapshotAt = sql.NullString{
					String: now.Add(-tc.age).UTC().Format(time.RFC3339),
					Valid:  true,
				}
			}
			if len(tc.intervals) > 0 {
				g.RecentIntervalsJSON = mustIntervalsJSON(t, tc.intervals)
			}
			if tc.verifyState != "" {
				g.LastVerifyState = sql.NullString{String: tc.verifyState, Valid: true}
			}
			if tc.verifyAge != nil {
				g.LastVerifyAt = sql.NullString{
					String: now.Add(-*tc.verifyAge).UTC().Format(time.RFC3339),
					Valid:  true,
				}
			}

			gid, err := st.UpsertGroup(ctx, g)
			if err != nil {
				t.Fatalf("UpsertGroup: %v", err)
			}
			if tc.pinnedSec != nil {
				if err := st.SetGroupPinnedInterval(ctx, gid, tc.pinnedSec); err != nil {
					t.Fatalf("SetGroupPinnedInterval: %v", err)
				}
			}

			eng := rules.New(st)

			// Conditions must be read-only: state in DB remains NULL before Evaluate.
			conds, err := eng.Conditions(ctx, agentID, now)
			if err != nil {
				t.Fatalf("Conditions: %v", err)
			}
			groupsBefore, err := st.ListGroupsByAgent(ctx, agentID)
			if err != nil {
				t.Fatalf("ListGroupsByAgent before Evaluate: %v", err)
			}
			if groupsBefore[0].State.Valid {
				t.Fatalf("Conditions modified group state to %q; expected read-only", groupsBefore[0].State.String)
			}

			if len(conds) != len(tc.wantConditions) {
				t.Fatalf("got %d conditions (%+v), want %d (%+v)", len(conds), conds, len(tc.wantConditions), tc.wantConditions)
			}
			for _, wc := range tc.wantConditions {
				c, ok := hasCondition(conds, wc.kind, wc.sev)
				if !ok {
					t.Fatalf("missing condition (%s, %s) in %+v", wc.kind, wc.sev, conds)
				}
				if c.GroupID != gid {
					t.Fatalf("condition GroupID = %d, want %d", c.GroupID, gid)
				}
				if c.Message == "" {
					t.Fatalf("condition Message must not be empty")
				}
			}

			// Evaluate must persist the computed state.
			if err := eng.Evaluate(ctx, agentID, now); err != nil {
				t.Fatalf("Evaluate: %v", err)
			}
			groupsAfter, err := st.ListGroupsByAgent(ctx, agentID)
			if err != nil {
				t.Fatalf("ListGroupsByAgent after Evaluate: %v", err)
			}
			if !groupsAfter[0].State.Valid || groupsAfter[0].State.String != tc.wantState {
				t.Fatalf("persisted State = %+v, want %q", groupsAfter[0].State, tc.wantState)
			}
		})
	}
}

func TestDatastoreConditions(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name      string
		used      int64
		total     int64
		estFullAt string
		wantKinds []string
	}{
		{
			name:      "usage above 90 percent triggers disk_full",
			used:      910,
			total:     1000,
			wantKinds: []string{"disk_full"},
		},
		{
			name:      "usage exactly 90 percent does not trigger disk_full",
			used:      900,
			total:     1000,
			wantKinds: nil,
		},
		{
			name:      "estimated full within 14d triggers disk_horizon",
			used:      500,
			total:     1000,
			estFullAt: now.Add(10 * 24 * time.Hour).Format(time.RFC3339),
			wantKinds: []string{"disk_horizon"},
		},
		{
			name:      "estimated full beyond 14d does not trigger disk_horizon",
			used:      500,
			total:     1000,
			estFullAt: now.Add(20 * 24 * time.Hour).Format(time.RFC3339),
			wantKinds: nil,
		},
		{
			name:      "both disk_full and disk_horizon",
			used:      950,
			total:     1000,
			estFullAt: now.Add(2 * 24 * time.Hour).Format(time.RFC3339),
			wantKinds: []string{"disk_full", "disk_horizon"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			st, agentID := openTestStore(t)
			ctx := context.Background()

			// Add a second agent with a full datastore to ensure agent filtering works.
			otherAgent, err := st.AddAgent(ctx, "other-pbs", "hash-2")
			if err != nil {
				t.Fatalf("AddAgent other: %v", err)
			}
			if err := st.UpsertDatastore(ctx, store.Datastore{
				AgentID:    otherAgent,
				Name:       "other-store",
				UsedBytes:  sql.NullInt64{Int64: 999, Valid: true},
				TotalBytes: sql.NullInt64{Int64: 1000, Valid: true},
			}); err != nil {
				t.Fatalf("UpsertDatastore other: %v", err)
			}

			var est sql.NullString
			if tc.estFullAt != "" {
				est = sql.NullString{String: tc.estFullAt, Valid: true}
			}
			if err := st.UpsertDatastore(ctx, store.Datastore{
				AgentID:         agentID,
				Name:            "tank",
				UsedBytes:       sql.NullInt64{Int64: tc.used, Valid: true},
				TotalBytes:      sql.NullInt64{Int64: tc.total, Valid: true},
				EstimatedFullAt: est,
			}); err != nil {
				t.Fatalf("UpsertDatastore: %v", err)
			}

			eng := rules.New(st)
			conds, err := eng.Conditions(ctx, agentID, now)
			if err != nil {
				t.Fatalf("Conditions: %v", err)
			}

			var gotKinds []string
			for _, c := range conds {
				if c.Datastore != "tank" {
					t.Fatalf("unexpected datastore %q (expected tank only)", c.Datastore)
				}
				if c.GroupID != 0 {
					t.Fatalf("disk condition GroupID = %d, want 0", c.GroupID)
				}
				gotKinds = append(gotKinds, c.Kind)
			}
			slices.Sort(gotKinds)
			wantSorted := slices.Clone(tc.wantKinds)
			slices.Sort(wantSorted)
			if !slices.Equal(gotKinds, wantSorted) {
				t.Fatalf("got kinds %v, want %v (conds=%+v)", gotKinds, wantSorted, conds)
			}
		})
	}
}

func TestSizeDropCondition(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name     string
		sizes    []int64 // oldest to newest (appended in order)
		wantDrop bool
	}{
		{
			name:     "newest less than 50 percent of median triggers size_drop",
			sizes:    []int64{1000, 1000, 1000, 400},
			wantDrop: true,
		},
		{
			name:     "newest above 50 percent of median does not trigger",
			sizes:    []int64{1000, 1000, 1000, 600},
			wantDrop: false,
		},
		{
			name:     "fewer than 3 prior samples does not trigger",
			sizes:    []int64{1000, 1000, 200},
			wantDrop: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			st, agentID := openTestStore(t)
			ctx := context.Background()

			gid, err := st.UpsertGroup(ctx, store.Group{
				AgentID:             agentID,
				Datastore:           "tank",
				BackupType:          "vm",
				BackupID:            "101",
				SnapshotCount:       sql.NullInt64{Int64: 5, Valid: true},
				LastSnapshotAt:      sql.NullString{String: now.Add(-10 * time.Minute).Format(time.RFC3339), Valid: true},
				LastVerifyState:     sql.NullString{String: "ok", Valid: true},
				LastVerifyAt:        sql.NullString{String: now.Add(-1 * time.Hour).Format(time.RFC3339), Valid: true},
				RecentIntervalsJSON: mustIntervalsJSON(t, []int64{3600, 3600, 3600}),
			})
			if err != nil {
				t.Fatalf("UpsertGroup: %v", err)
			}
			for _, sz := range tc.sizes {
				if err := st.AppendSizeHistory(ctx, gid, now.Format(time.RFC3339), sz); err != nil {
					t.Fatalf("AppendSizeHistory: %v", err)
				}
			}

			conds, err := rules.New(st).Conditions(ctx, agentID, now)
			if err != nil {
				t.Fatalf("Conditions: %v", err)
			}
			c, got := hasCondition(conds, "size_drop", rules.SeverityWarning)
			if got != tc.wantDrop {
				t.Fatalf("size_drop = %v, want %v (conds=%+v)", got, tc.wantDrop, conds)
			}
			if got && !strings.Contains(c.Message, "%") {
				t.Fatalf("size_drop message %q should contain percentage", c.Message)
			}
		})
	}
}

func TestMassDeletionCondition(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name     string
		prev     *int64
		curr     int64
		wantMass bool
	}{
		{
			name:     "drop of 80 snapshots (100 to 20) triggers mass_deletion",
			prev:     ptrInt64(100),
			curr:     20,
			wantMass: true,
		},
		{
			name:     "drop over 50 percent (8 to 3) triggers mass_deletion",
			prev:     ptrInt64(8),
			curr:     3,
			wantMass: true,
		},
		{
			name:     "normal pruning (100 to 95) does not trigger",
			prev:     ptrInt64(100),
			curr:     95,
			wantMass: false,
		},
		{
			name:     "first report without prev count does not trigger",
			prev:     nil,
			curr:     20,
			wantMass: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			st, agentID := openTestStore(t)
			ctx := context.Background()

			base := store.Group{
				AgentID:             agentID,
				Datastore:           "tank",
				BackupType:          "vm",
				BackupID:            "102",
				LastSnapshotAt:      sql.NullString{String: now.Add(-10 * time.Minute).Format(time.RFC3339), Valid: true},
				LastVerifyState:     sql.NullString{String: "ok", Valid: true},
				LastVerifyAt:        sql.NullString{String: now.Add(-1 * time.Hour).Format(time.RFC3339), Valid: true},
				RecentIntervalsJSON: mustIntervalsJSON(t, []int64{3600, 3600, 3600}),
			}
			if tc.prev != nil {
				base.SnapshotCount = sql.NullInt64{Int64: *tc.prev, Valid: true}
				if _, err := st.UpsertGroup(ctx, base); err != nil {
					t.Fatalf("UpsertGroup initial: %v", err)
				}
			}
			base.SnapshotCount = sql.NullInt64{Int64: tc.curr, Valid: true}
			if _, err := st.UpsertGroup(ctx, base); err != nil {
				t.Fatalf("UpsertGroup current: %v", err)
			}

			conds, err := rules.New(st).Conditions(ctx, agentID, now)
			if err != nil {
				t.Fatalf("Conditions: %v", err)
			}
			_, got := hasCondition(conds, "mass_deletion", rules.SeverityCritical)
			if got != tc.wantMass {
				t.Fatalf("mass_deletion = %v, want %v (conds=%+v)", got, tc.wantMass, conds)
			}
		})
	}
}

func TestEvaluatePreservesStateSinceWhenUnchanged(t *testing.T) {
	st, agentID := openTestStore(t)
	ctx := context.Background()

	t1 := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	t2 := t1.Add(5 * time.Minute)

	_, err := st.UpsertGroup(ctx, store.Group{
		AgentID:             agentID,
		Datastore:           "tank",
		BackupType:          "vm",
		BackupID:            "103",
		SnapshotCount:       sql.NullInt64{Int64: 5, Valid: true},
		LastSnapshotAt:      sql.NullString{String: t1.Add(-10 * time.Minute).Format(time.RFC3339), Valid: true},
		RecentIntervalsJSON: mustIntervalsJSON(t, []int64{3600, 3600, 3600}),
	})
	if err != nil {
		t.Fatalf("UpsertGroup: %v", err)
	}

	eng := rules.New(st)
	if err := eng.Evaluate(ctx, agentID, t1); err != nil {
		t.Fatalf("Evaluate t1: %v", err)
	}
	if err := eng.Evaluate(ctx, agentID, t2); err != nil {
		t.Fatalf("Evaluate t2: %v", err)
	}

	groups, err := st.ListGroupsByAgent(ctx, agentID)
	if err != nil {
		t.Fatalf("ListGroupsByAgent: %v", err)
	}
	if groups[0].State.String != "ok" {
		t.Fatalf("State = %q, want ok", groups[0].State.String)
	}
	if groups[0].StateSince.String != t1.Format(time.RFC3339) {
		t.Fatalf("StateSince = %q, want %q (must not update when state unchanged)", groups[0].StateSince.String, t1.Format(time.RFC3339))
	}
}

func ptrDur(d time.Duration) *time.Duration { return &d }
func ptrInt64(v int64) *int64               { return &v }
