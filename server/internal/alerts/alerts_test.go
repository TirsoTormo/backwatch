package alerts_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TirsoTormo/backwatch/server/internal/alerts"
	"github.com/TirsoTormo/backwatch/server/internal/rules"
	"github.com/TirsoTormo/backwatch/server/internal/store"
)

func openTestEnv(t *testing.T) (*store.Store, *alerts.Engine) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	r := rules.New(st)
	eng := alerts.New(st, r)
	return st, eng
}

func mustIntervalsJSON(t *testing.T, intervals []int64) sql.NullString {
	t.Helper()
	b, err := json.Marshal(intervals)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	return sql.NullString{String: string(b), Valid: true}
}

// seedGroup creates a group with healthy verification by default so cadence
// rules can be isolated cleanly.
func seedGroup(t *testing.T, st *store.Store, agentID int64, datastore, backupID string, lastSnap, lastVerify time.Time, count int64, intervals []int64) int64 {
	t.Helper()
	ctx := context.Background()
	gid, err := st.UpsertGroup(ctx, store.Group{
		AgentID:             agentID,
		Datastore:           datastore,
		BackupType:          "vm",
		BackupID:            backupID,
		LastSnapshotAt:      sql.NullString{String: lastSnap.UTC().Format(time.RFC3339), Valid: true},
		LastVerifyState:     sql.NullString{String: "ok", Valid: true},
		LastVerifyAt:        sql.NullString{String: lastVerify.UTC().Format(time.RFC3339), Valid: true},
		RecentIntervalsJSON: mustIntervalsJSON(t, intervals),
		SnapshotCount:       sql.NullInt64{Int64: count, Valid: true},
	})
	if err != nil {
		t.Fatalf("UpsertGroup: %v", err)
	}
	return gid
}

func TestDefaults(t *testing.T) {
	st, eng := openTestEnv(t)
	if eng.Store != st {
		t.Fatalf("Store mismatch")
	}
	if eng.Rules == nil {
		t.Fatalf("Rules is nil")
	}
	if eng.ReminderInterval != 6*time.Hour {
		t.Fatalf("ReminderInterval = %v, want 6h", eng.ReminderInterval)
	}
	if eng.AgentDownAfter != 15*time.Minute {
		t.Fatalf("AgentDownAfter = %v, want 15m", eng.AgentDownAfter)
	}
}

func TestSyncLifecycleAndTransitions(t *testing.T) {
	type step struct {
		name          string
		at            time.Time
		setup         func(t *testing.T, st *store.Store, agentID, groupID int64, at time.Time)
		wantReason    string // "" means expect 0 notifications
		wantKind      string
		wantSubject   string
		wantSeverity  string
		wantState     string // expected DB row state after step
		wantCount     int64  // expected NotifiedCount in DB
		wantFiringLen int
	}

	t0 := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	st, eng := openTestEnv(t)
	ctx := context.Background()

	agentID, err := st.AddAgent(ctx, "homelab", "hash-1")
	if err != nil {
		t.Fatalf("AddAgent: %v", err)
	}
	if err := st.TouchAgentReport(ctx, agentID, t0); err != nil {
		t.Fatalf("TouchAgentReport: %v", err)
	}

	// 1h cadence; last snapshot 2h10m ago -> FAILED (critical).
	groupID := seedGroup(t, st, agentID, "tank", "100",
		t0.Add(-(2*time.Hour + 10*time.Minute)),
		t0.Add(-1*time.Hour),
		10, []int64{3600, 3600, 3600, 3600},
	)
	if err := st.SetGroupState(ctx, groupID, "failed", t0); err != nil {
		t.Fatalf("SetGroupState: %v", err)
	}

	steps := []step{
		{
			name:          "1_first_failed_fires",
			at:            t0,
			wantReason:    "firing",
			wantKind:      "failed",
			wantSubject:   "group:1",
			wantSeverity:  "critical",
			wantState:     "firing",
			wantCount:     1,
			wantFiringLen: 1,
		},
		{
			name: "2_dedup_within_reminder_interval",
			at:   t0.Add(1 * time.Minute),
			setup: func(t *testing.T, st *store.Store, agentID, _ int64, at time.Time) {
				if err := st.TouchAgentReport(ctx, agentID, at); err != nil {
					t.Fatalf("TouchAgentReport: %v", err)
				}
			},
			wantReason:    "",
			wantState:     "firing",
			wantCount:     1,
			wantFiringLen: 1,
		},
		{
			name: "3_reminder_after_6h1m",
			at:   t0.Add(6*time.Hour + 1*time.Minute),
			setup: func(t *testing.T, st *store.Store, agentID, _ int64, at time.Time) {
				if err := st.TouchAgentReport(ctx, agentID, at); err != nil {
					t.Fatalf("TouchAgentReport: %v", err)
				}
			},
			wantReason:    "reminder",
			wantKind:      "failed",
			wantSubject:   "group:1",
			wantSeverity:  "critical",
			wantState:     "firing",
			wantCount:     2,
			wantFiringLen: 1,
		},
		{
			name: "4_recovery_when_group_ok",
			at:   t0.Add(6*time.Hour + 5*time.Minute),
			setup: func(t *testing.T, st *store.Store, agentID, gid int64, at time.Time) {
				if err := st.TouchAgentReport(ctx, agentID, at); err != nil {
					t.Fatalf("TouchAgentReport: %v", err)
				}
				seedGroup(t, st, agentID, "tank", "100",
					at.Add(-10*time.Minute),
					at.Add(-10*time.Minute),
					11, []int64{3600, 3600, 3600, 3600},
				)
				if err := st.SetGroupState(ctx, gid, "ok", at); err != nil {
					t.Fatalf("SetGroupState: %v", err)
				}
			},
			wantReason:    "recovery",
			wantKind:      "failed",
			wantSubject:   "group:1",
			wantSeverity:  "critical",
			wantState:     "resolved",
			wantCount:     2,
			wantFiringLen: 0,
		},
		{
			name: "5_refire_after_resolve",
			at:   t0.Add(10 * time.Hour),
			setup: func(t *testing.T, st *store.Store, agentID, gid int64, at time.Time) {
				if err := st.TouchAgentReport(ctx, agentID, at); err != nil {
					t.Fatalf("TouchAgentReport: %v", err)
				}
				seedGroup(t, st, agentID, "tank", "100",
					at.Add(-3*time.Hour),
					at.Add(-1*time.Hour),
					11, []int64{3600, 3600, 3600, 3600},
				)
				if err := st.SetGroupState(ctx, gid, "failed", at); err != nil {
					t.Fatalf("SetGroupState: %v", err)
				}
			},
			wantReason:    "firing",
			wantKind:      "failed",
			wantSubject:   "group:1",
			wantSeverity:  "critical",
			wantState:     "firing",
			wantCount:     1,
			wantFiringLen: 1,
		},
	}

	for _, tc := range steps {
		t.Run(tc.name, func(t *testing.T) {
			if tc.setup != nil {
				tc.setup(t, st, agentID, groupID, tc.at)
			}
			notifs, err := eng.Sync(ctx, tc.at)
			if err != nil {
				t.Fatalf("Sync: %v", err)
			}
			if tc.wantReason == "" {
				if len(notifs) != 0 {
					t.Fatalf("got %d notifications %+v, want 0", len(notifs), notifs)
				}
			} else {
				if len(notifs) != 1 {
					t.Fatalf("got %d notifications %+v, want 1", len(notifs), notifs)
				}
				n := notifs[0]
				if n.AgentID != agentID || n.Kind != tc.wantKind || n.Subject != tc.wantSubject ||
					n.Severity != tc.wantSeverity || n.Reason != tc.wantReason || !n.At.Equal(tc.at) {
					t.Fatalf("unexpected notification: %+v", n)
				}
				if tc.wantReason == "recovery" && !strings.Contains(n.Message, "recovered") {
					t.Fatalf("recovery message %q missing 'recovered'", n.Message)
				}
			}

			row, err := st.GetAlert(ctx, agentID, "failed", "group:1")
			if err != nil {
				t.Fatalf("GetAlert: %v", err)
			}
			if row.State != tc.wantState {
				t.Fatalf("row.State = %q, want %q", row.State, tc.wantState)
			}
			if row.NotifiedCount != tc.wantCount {
				t.Fatalf("row.NotifiedCount = %d, want %d", row.NotifiedCount, tc.wantCount)
			}
			if tc.wantState == "resolved" && (!row.ResolvedAt.Valid || row.ResolvedAt.String != tc.at.UTC().Format(time.RFC3339)) {
				t.Fatalf("row.ResolvedAt = %+v, want %q", row.ResolvedAt, tc.at.UTC().Format(time.RFC3339))
			}
			if tc.wantState == "firing" && row.ResolvedAt.Valid {
				t.Fatalf("row.ResolvedAt = %+v, want NULL while firing", row.ResolvedAt)
			}
			if tc.name == "2_dedup_within_reminder_interval" {
				if row.FirstSeen != t0.UTC().Format(time.RFC3339) {
					t.Fatalf("row.FirstSeen = %q, want preserved %q", row.FirstSeen, t0.UTC().Format(time.RFC3339))
				}
				if row.LastSeen != tc.at.UTC().Format(time.RFC3339) {
					t.Fatalf("row.LastSeen = %q, want updated %q", row.LastSeen, tc.at.UTC().Format(time.RFC3339))
				}
			}
			if tc.name == "5_refire_after_resolve" {
				wantAt := tc.at.UTC().Format(time.RFC3339)
				if row.LastSeen != wantAt || !row.LastNotified.Valid || row.LastNotified.String != wantAt {
					t.Fatalf("re-fire timestamps LastSeen=%q LastNotified=%+v, want %q", row.LastSeen, row.LastNotified, wantAt)
				}
			}

			firing, err := st.ListFiringAlerts(ctx)
			if err != nil {
				t.Fatalf("ListFiringAlerts: %v", err)
			}
			if len(firing) != tc.wantFiringLen {
				t.Fatalf("ListFiringAlerts len = %d, want %d", len(firing), tc.wantFiringLen)
			}
		})
	}
}

func TestSyncAgentCases(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name      string
		setup     func(t *testing.T, st *store.Store) int64
		wantKinds []string
		wantSubj  []string
		checkMsg  func(t *testing.T, notifs []alerts.Notification)
	}{
		{
			name: "6_stale_agent_suppresses_group_conditions",
			setup: func(t *testing.T, st *store.Store) int64 {
				ctx := context.Background()
				aid, err := st.AddAgent(ctx, "pbs-remote", "h-stale")
				if err != nil {
					t.Fatalf("AddAgent: %v", err)
				}
				// Last reported 20m ago (> 15m AgentDownAfter).
				if err := st.TouchAgentReport(ctx, aid, now.Add(-20*time.Minute)); err != nil {
					t.Fatalf("TouchAgentReport: %v", err)
				}
				// Even with PBS unreachable and a failed group, only agent_down fires.
				if err := st.UpsertAgentPBS(ctx, aid, false, "timeout", now.Add(-20*time.Minute)); err != nil {
					t.Fatalf("UpsertAgentPBS: %v", err)
				}
				seedGroup(t, st, aid, "tank", "100",
					now.Add(-4*time.Hour), now.Add(-1*time.Hour),
					10, []int64{3600, 3600, 3600},
				)
				return aid
			},
			wantKinds: []string{"agent_down"},
			wantSubj:  []string{""},
			checkMsg: func(t *testing.T, notifs []alerts.Notification) {
				if !strings.Contains(notifs[0].Message, "pbs-remote") || !strings.Contains(notifs[0].Message, "20m0s") {
					t.Fatalf("unexpected agent_down message: %q", notifs[0].Message)
				}
				if notifs[0].Severity != "critical" {
					t.Fatalf("severity = %q, want critical", notifs[0].Severity)
				}
			},
		},
		{
			name: "6b_never_reported_agent_down",
			setup: func(t *testing.T, st *store.Store) int64 {
				ctx := context.Background()
				aid, err := st.AddAgent(ctx, "", "h-never")
				if err != nil {
					t.Fatalf("AddAgent: %v", err)
				}
				return aid
			},
			wantKinds: []string{"agent_down"},
			wantSubj:  []string{""},
			checkMsg: func(t *testing.T, notifs []alerts.Notification) {
				if !strings.Contains(notifs[0].Message, "has never reported") {
					t.Fatalf("unexpected never-reported message: %q", notifs[0].Message)
				}
			},
		},
		{
			name: "7_pbs_unreachable_fires_agent_unreadable",
			setup: func(t *testing.T, st *store.Store) int64 {
				ctx := context.Background()
				aid, err := st.AddAgent(ctx, "pbs-lab", "h-pbs")
				if err != nil {
					t.Fatalf("AddAgent: %v", err)
				}
				if err := st.TouchAgentReport(ctx, aid, now.Add(-2*time.Minute)); err != nil {
					t.Fatalf("TouchAgentReport: %v", err)
				}
				if err := st.UpsertAgentPBS(ctx, aid, false, "dial tcp: connection refused", now.Add(-2*time.Minute)); err != nil {
					t.Fatalf("UpsertAgentPBS: %v", err)
				}
				return aid
			},
			wantKinds: []string{"agent_unreadable"},
			wantSubj:  []string{""},
			checkMsg: func(t *testing.T, notifs []alerts.Notification) {
				if !strings.Contains(notifs[0].Message, "pbs-lab") || !strings.Contains(notifs[0].Message, "connection refused") {
					t.Fatalf("unexpected agent_unreadable message: %q", notifs[0].Message)
				}
				if notifs[0].Severity != "critical" {
					t.Fatalf("severity = %q, want critical", notifs[0].Severity)
				}
			},
		},
		{
			name: "7b_pbs_unreachable_with_empty_error_and_failed_group",
			setup: func(t *testing.T, st *store.Store) int64 {
				ctx := context.Background()
				aid, err := st.AddAgent(ctx, "pbs-both", "h-both")
				if err != nil {
					t.Fatalf("AddAgent: %v", err)
				}
				if err := st.TouchAgentReport(ctx, aid, now.Add(-1*time.Minute)); err != nil {
					t.Fatalf("TouchAgentReport: %v", err)
				}
				if err := st.UpsertAgentPBS(ctx, aid, false, "", now.Add(-1*time.Minute)); err != nil {
					t.Fatalf("UpsertAgentPBS: %v", err)
				}
				seedGroup(t, st, aid, "tank", "101",
					now.Add(-3*time.Hour), now.Add(-1*time.Hour),
					10, []int64{3600, 3600, 3600},
				)
				return aid
			},
			wantKinds: []string{"agent_unreadable", "failed"},
			wantSubj:  []string{"", "group:1"},
			checkMsg: func(t *testing.T, notifs []alerts.Notification) {
				if !strings.Contains(notifs[0].Message, "unknown") {
					t.Fatalf("expected 'unknown' fallback in message %q", notifs[0].Message)
				}
			},
		},
		{
			name: "8_ok_group_emits_no_alerts",
			setup: func(t *testing.T, st *store.Store) int64 {
				ctx := context.Background()
				aid, err := st.AddAgent(ctx, "pbs-ok", "h-ok")
				if err != nil {
					t.Fatalf("AddAgent: %v", err)
				}
				if err := st.TouchAgentReport(ctx, aid, now.Add(-1*time.Minute)); err != nil {
					t.Fatalf("TouchAgentReport: %v", err)
				}
				if err := st.UpsertAgentPBS(ctx, aid, true, "", now.Add(-1*time.Minute)); err != nil {
					t.Fatalf("UpsertAgentPBS: %v", err)
				}
				gid := seedGroup(t, st, aid, "tank", "102",
					now.Add(-30*time.Minute), now.Add(-30*time.Minute),
					10, []int64{3600, 3600, 3600},
				)
				if err := st.SetGroupState(ctx, gid, "ok", now); err != nil {
					t.Fatalf("SetGroupState: %v", err)
				}
				return aid
			},
			wantKinds: nil,
			wantSubj:  nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			st, eng := openTestEnv(t)
			ctx := context.Background()
			aid := tc.setup(t, st)

			notifs, err := eng.Sync(ctx, now)
			if err != nil {
				t.Fatalf("Sync: %v", err)
			}
			if len(notifs) != len(tc.wantKinds) {
				t.Fatalf("got %d notifications %+v, want %d (%v)", len(notifs), notifs, len(tc.wantKinds), tc.wantKinds)
			}
			for i, n := range notifs {
				if n.AgentID != aid {
					t.Fatalf("notif[%d].AgentID = %d, want %d", i, n.AgentID, aid)
				}
				if n.Kind != tc.wantKinds[i] || n.Subject != tc.wantSubj[i] {
					t.Fatalf("notif[%d] = (%q, %q), want (%q, %q)", i, n.Kind, n.Subject, tc.wantKinds[i], tc.wantSubj[i])
				}
				if n.Reason != "firing" {
					t.Fatalf("notif[%d].Reason = %q, want firing", i, n.Reason)
				}
			}
			if tc.checkMsg != nil {
				tc.checkMsg(t, notifs)
			}
			// Idempotent on immediate second Sync.
			again, err := eng.Sync(ctx, now)
			if err != nil {
				t.Fatalf("second Sync: %v", err)
			}
			if len(again) != 0 {
				t.Fatalf("expected 0 notifications on immediate repeat Sync, got %+v", again)
			}
			if tc.name == "8_ok_group_emits_no_alerts" {
				firing, err := st.ListFiringAlerts(ctx)
				if err != nil {
					t.Fatalf("ListFiringAlerts: %v", err)
				}
				if len(firing) != 0 {
					t.Fatalf("expected 0 firing alerts for OK group, got %+v", firing)
				}
			}
		})
	}
}

func TestSyncDatastoreSubjectAndStoreError(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	st, eng := openTestEnv(t)
	ctx := context.Background()

	aid, err := st.AddAgent(ctx, "pbs-disk", "h-disk")
	if err != nil {
		t.Fatalf("AddAgent: %v", err)
	}
	if err := st.TouchAgentReport(ctx, aid, now.Add(-1*time.Minute)); err != nil {
		t.Fatalf("TouchAgentReport: %v", err)
	}
	if err := st.UpsertDatastore(ctx, store.Datastore{
		AgentID:    aid,
		Name:       "nvme-pool",
		UsedBytes:  sql.NullInt64{Int64: 95, Valid: true},
		TotalBytes: sql.NullInt64{Int64: 100, Valid: true},
	}); err != nil {
		t.Fatalf("UpsertDatastore: %v", err)
	}

	notifs, err := eng.Sync(ctx, now)
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if len(notifs) != 1 || notifs[0].Kind != "disk_full" || notifs[0].Subject != "datastore:nvme-pool" {
		t.Fatalf("unexpected datastore notifications: %+v", notifs)
	}

	// Closed store returns a wrapped error.
	if err := st.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := eng.Sync(ctx, now); err == nil {
		t.Fatalf("expected error from Sync on closed store, got nil")
	}
}
