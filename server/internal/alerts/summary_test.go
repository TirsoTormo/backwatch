package alerts_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TirsoTormo/backwatch/server/internal/alerts"
	"github.com/TirsoTormo/backwatch/server/internal/store"
)

func openSummaryTestStore(t *testing.T) *store.Store {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "summary.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestCompose(t *testing.T) {
	now := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	staleAfter := 15 * time.Minute

	t.Run("empty_store", func(t *testing.T) {
		ctx := context.Background()
		st := openSummaryTestStore(t)

		d, err := alerts.Compose(ctx, st, now, staleAfter)
		if err != nil {
			t.Fatalf("Compose: %v", err)
		}
		if !d.GeneratedAt.Equal(now) {
			t.Fatalf("GeneratedAt = %v, want %v", d.GeneratedAt, now)
		}
		if d.Groups != 0 || d.OK != 0 || d.Late != 0 || d.Failed != 0 || d.Learning != 0 {
			t.Fatalf("unexpected group counts: %+v", d)
		}
		if len(d.Firing) != 0 || len(d.Datastores) != 0 || len(d.Agents) != 0 {
			t.Fatalf("expected empty slices, got firing=%d datastores=%d agents=%d",
				len(d.Firing), len(d.Datastores), len(d.Agents))
		}
	})

	t.Run("seeded_store", func(t *testing.T) {
		ctx := context.Background()
		st := openSummaryTestStore(t)

		// Agents:
		// 1. Healthy & fresh -> MUST NOT be in Digest.Agents.
		healthyID, err := st.AddAgent(ctx, "pve-healthy", "tok-secret-healthy-hash")
		if err != nil {
			t.Fatalf("AddAgent healthy: %v", err)
		}
		if err := st.TouchAgentReport(ctx, healthyID, now.Add(-5*time.Minute)); err != nil {
			t.Fatalf("TouchAgentReport healthy: %v", err)
		}
		if err := st.UpsertAgentPBS(ctx, healthyID, true, "", now.Add(-5*time.Minute)); err != nil {
			t.Fatalf("UpsertAgentPBS healthy: %v", err)
		}

		// 2. Stale agent (last report 30m ago > 15m staleAfter) with empty name -> fallback "agent-<id>".
		staleID, err := st.AddAgent(ctx, "", "tok-secret-stale-hash")
		if err != nil {
			t.Fatalf("AddAgent stale: %v", err)
		}
		staleReportAt := now.Add(-30 * time.Minute)
		if err := st.TouchAgentReport(ctx, staleID, staleReportAt); err != nil {
			t.Fatalf("TouchAgentReport stale: %v", err)
		}
		if err := st.UpsertAgentPBS(ctx, staleID, true, "", staleReportAt); err != nil {
			t.Fatalf("UpsertAgentPBS stale: %v", err)
		}

		// 3. Fresh but PBS-unreachable agent -> MUST be in Digest.Agents with Unreachable=true, Stale=false.
		unreachID, err := st.AddAgent(ctx, "pbs-offsite", "tok-secret-unreach-hash")
		if err != nil {
			t.Fatalf("AddAgent unreach: %v", err)
		}
		unreachReportAt := now.Add(-2 * time.Minute)
		if err := st.TouchAgentReport(ctx, unreachID, unreachReportAt); err != nil {
			t.Fatalf("TouchAgentReport unreach: %v", err)
		}
		if err := st.UpsertAgentPBS(ctx, unreachID, false, "connection refused", unreachReportAt); err != nil {
			t.Fatalf("UpsertAgentPBS unreach: %v", err)
		}

		// 4. Never-reported agent (LastReportAt NULL) -> Stale=true.
		neverID, err := st.AddAgent(ctx, "pve-never", "tok-secret-never-hash")
		if err != nil {
			t.Fatalf("AddAgent never: %v", err)
		}

		// Groups across all states, plus NULL state -> learning.
		groupStates := []struct {
			backupID string
			state    string // "" leaves state NULL
		}{
			{"100", "ok"},
			{"101", "ok"},
			{"102", "late"},
			{"103", "failed"},
			{"104", "learning"},
			{"105", ""},
		}
		for _, gs := range groupStates {
			gid, err := st.UpsertGroup(ctx, store.Group{
				AgentID:    healthyID,
				Datastore:  "tank",
				BackupType: "vm",
				BackupID:   gs.backupID,
			})
			if err != nil {
				t.Fatalf("UpsertGroup %s: %v", gs.backupID, err)
			}
			if gs.state != "" {
				if err := st.SetGroupState(ctx, gid, gs.state, now); err != nil {
					t.Fatalf("SetGroupState %s: %v", gs.backupID, err)
				}
			}
		}

		// Firing alerts (and one resolved alert that must be ignored).
		seedAlerts := []store.Alert{
			{
				AgentID:   healthyID,
				Kind:      "late",
				Subject:   "group:3",
				State:     "firing",
				Severity:  "warning",
				Message:   sql.NullString{String: "vm/102 backup is late", Valid: true},
				FirstSeen: now.Add(-3 * time.Hour).UTC().Format(time.RFC3339),
				LastSeen:  now.UTC().Format(time.RFC3339),
			},
			{
				AgentID:   healthyID,
				Kind:      "failed",
				Subject:   "group:4",
				State:     "firing",
				Severity:  "critical",
				Message:   sql.NullString{String: "vm/103 backup failed", Valid: true},
				FirstSeen: now.Add(-1 * time.Hour).UTC().Format(time.RFC3339),
				LastSeen:  now.UTC().Format(time.RFC3339),
			},
			{
				AgentID:   unreachID,
				Kind:      "agent_unreadable",
				Subject:   "",
				State:     "firing",
				Severity:  "critical",
				Message:   sql.NullString{String: "pbs-offsite cannot read PBS", Valid: true},
				FirstSeen: now.Add(-4 * time.Hour).UTC().Format(time.RFC3339),
				LastSeen:  now.UTC().Format(time.RFC3339),
			},
			{
				AgentID:   healthyID,
				Kind:      "late",
				Subject:   "group:1",
				State:     "resolved",
				Severity:  "warning",
				Message:   sql.NullString{String: "already resolved", Valid: true},
				FirstSeen: now.Add(-10 * time.Hour).UTC().Format(time.RFC3339),
				LastSeen:  now.Add(-9 * time.Hour).UTC().Format(time.RFC3339),
			},
		}
		for _, a := range seedAlerts {
			if _, err := st.UpsertAlert(ctx, a); err != nil {
				t.Fatalf("UpsertAlert %s/%s: %v", a.Kind, a.Subject, err)
			}
		}

		// Datastores: 80% used with estimate, and one with missing usage & empty estimate.
		if err := st.UpsertDatastore(ctx, store.Datastore{
			AgentID:         healthyID,
			Name:            "tank",
			UsedBytes:       sql.NullInt64{Int64: 800, Valid: true},
			TotalBytes:      sql.NullInt64{Int64: 1000, Valid: true},
			EstimatedFullAt: sql.NullString{String: "2026-12-25T00:00:00Z", Valid: true},
		}); err != nil {
			t.Fatalf("UpsertDatastore tank: %v", err)
		}
		if err := st.UpsertDatastore(ctx, store.Datastore{
			AgentID:    healthyID,
			Name:       "cold",
			UsedBytes:  sql.NullInt64{Valid: false},
			TotalBytes: sql.NullInt64{Int64: 0, Valid: true},
		}); err != nil {
			t.Fatalf("UpsertDatastore cold: %v", err)
		}

		d, err := alerts.Compose(ctx, st, now, staleAfter)
		if err != nil {
			t.Fatalf("Compose: %v", err)
		}

		// Check group counts: 6 total = 2 ok, 1 late, 1 failed, 2 learning.
		if d.Groups != 6 || d.OK != 2 || d.Late != 1 || d.Failed != 1 || d.Learning != 2 {
			t.Fatalf("group counts = {Groups:%d OK:%d Late:%d Failed:%d Learning:%d}, want {6 2 1 1 2}",
				d.Groups, d.OK, d.Late, d.Failed, d.Learning)
		}

		// Check firing alerts: critical (4h), critical (1h), warning (3h).
		if len(d.Firing) != 3 {
			t.Fatalf("len(Firing) = %d, want 3: %+v", len(d.Firing), d.Firing)
		}
		wantFiring := []alerts.FiringItem{
			{Kind: "agent_unreadable", Subject: "", Severity: "critical", Message: "pbs-offsite cannot read PBS", Age: 4 * time.Hour},
			{Kind: "failed", Subject: "group:4", Severity: "critical", Message: "vm/103 backup failed", Age: 1 * time.Hour},
			{Kind: "late", Subject: "group:3", Severity: "warning", Message: "vm/102 backup is late", Age: 3 * time.Hour},
		}
		for i, want := range wantFiring {
			if d.Firing[i] != want {
				t.Errorf("Firing[%d] = %+v, want %+v", i, d.Firing[i], want)
			}
		}

		// Check datastores.
		if len(d.Datastores) != 2 {
			t.Fatalf("len(Datastores) = %d, want 2", len(d.Datastores))
		}
		wantDS := []alerts.DatastoreItem{
			{Name: "tank", UsedPct: 80, HasUsage: true, EstimatedFullAt: "2026-12-25T00:00:00Z"},
			{Name: "cold", UsedPct: 0, HasUsage: false, EstimatedFullAt: "—"},
		}
		for i, want := range wantDS {
			if d.Datastores[i] != want {
				t.Errorf("Datastores[%d] = %+v, want %+v", i, d.Datastores[i], want)
			}
		}

		// Check noteworthy agents (healthyID must be absent).
		wantAgents := []alerts.AgentItem{
			{
				Name:         "agent-2",
				Stale:        true,
				Unreachable:  false,
				LastReportAt: staleReportAt.UTC().Format(time.RFC3339),
			},
			{
				Name:         "pbs-offsite",
				Stale:        false,
				Unreachable:  true,
				LastReportAt: unreachReportAt.UTC().Format(time.RFC3339),
			},
			{
				Name:         "pve-never",
				Stale:        true,
				Unreachable:  false,
				LastReportAt: "",
			},
		}
		if len(d.Agents) != len(wantAgents) {
			t.Fatalf("len(Agents) = %d (IDs: never=%d), want %d: %+v", len(d.Agents), neverID, len(wantAgents), d.Agents)
		}
		for i, want := range wantAgents {
			if d.Agents[i] != want {
				t.Errorf("Agents[%d] = %+v, want %+v", i, d.Agents[i], want)
			}
		}

		// Ensure TokenHash never leaks into rendered output.
		title, body := d.Render()
		for _, secret := range []string{
			"tok-secret-healthy-hash",
			"tok-secret-stale-hash",
			"tok-secret-unreach-hash",
			"tok-secret-never-hash",
		} {
			if strings.Contains(title, secret) || strings.Contains(body, secret) {
				t.Fatalf("secret %q leaked into rendered digest", secret)
			}
		}
	})
}

func TestRender(t *testing.T) {
	genAt := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)

	tests := []struct {
		name           string
		digest         alerts.Digest
		wantTitleParts []string
		wantBodyParts  []string
	}{
		{
			name: "populated_digest",
			digest: alerts.Digest{
				GeneratedAt: genAt,
				Groups:      10,
				OK:          6,
				Late:        1,
				Failed:      2,
				Learning:    1,
				Firing: []alerts.FiringItem{
					{
						Kind:     "failed",
						Subject:  "group:4",
						Severity: "critical",
						Message:  "tank vm/103 backup failed",
						Age:      3 * time.Hour,
					},
				},
				Datastores: []alerts.DatastoreItem{
					{Name: "tank", UsedPct: 87, HasUsage: true, EstimatedFullAt: "2026-12-20T00:00:00Z"},
				},
				Agents: []alerts.AgentItem{
					{Name: "pve-lab", Stale: true, Unreachable: false, LastReportAt: "2026-12-10T08:00:00Z"},
				},
			},
			wantTitleParts: []string{"Backwatch", "2026-12-10"},
			wantBodyParts: []string{
				"10",
				"2 failed",
				"tank vm/103 backup failed",
				"tank",
				"87%",
				"2026-12-20T00:00:00Z",
				"pve-lab",
			},
		},
		{
			name: "empty_digest",
			digest: alerts.Digest{
				GeneratedAt: genAt,
				Groups:      3,
				OK:          3,
			},
			wantTitleParts: []string{"Backwatch", "2026-12-10"},
			wantBodyParts: []string{
				"0 failed",
				"none",
				"healthy",
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			title, body := tc.digest.Render()
			if strings.Contains(title, "\n") {
				t.Errorf("title should be single-line, got %q", title)
			}
			for _, part := range tc.wantTitleParts {
				if !strings.Contains(title, part) {
					t.Errorf("title %q missing %q", title, part)
				}
			}
			for _, part := range tc.wantBodyParts {
				if !strings.Contains(body, part) {
					t.Errorf("body missing %q:\n%s", part, body)
				}
			}
		})
	}
}

func TestNextWeekly(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatalf("LoadLocation: %v", err)
	}

	tests := []struct {
		name    string
		now     time.Time
		weekday time.Weekday
		hour    int
		min     int
		want    time.Time
	}{
		{
			name:    "wednesday_to_next_monday_0900",
			now:     time.Date(2026, 12, 9, 14, 30, 0, 0, time.UTC), // Wednesday
			weekday: time.Monday,
			hour:    9,
			min:     0,
			want:    time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC),
		},
		{
			name:    "exact_target_returns_following_week",
			now:     time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC), // Monday 09:00:00
			weekday: time.Monday,
			hour:    9,
			min:     0,
			want:    time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC),
		},
		{
			name:    "subsecond_past_target_returns_following_week",
			now:     time.Date(2026, 12, 14, 9, 0, 0, 1, time.UTC), // Monday 09:00:00.000000001
			weekday: time.Monday,
			hour:    9,
			min:     0,
			want:    time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC),
		},
		{
			name:    "earlier_same_weekday_returns_today",
			now:     time.Date(2026, 12, 14, 8, 59, 59, 0, time.UTC), // Monday 08:59:59
			weekday: time.Monday,
			hour:    9,
			min:     0,
			want:    time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC),
		},
		{
			name:    "later_same_weekday_returns_next_week",
			now:     time.Date(2026, 12, 14, 18, 0, 0, 0, time.UTC), // Monday 18:00
			weekday: time.Monday,
			hour:    9,
			min:     0,
			want:    time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC),
		},
		{
			name:    "year_boundary_rollover",
			now:     time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC), // Wednesday
			weekday: time.Monday,
			hour:    9,
			min:     0,
			want:    time.Date(2027, 1, 4, 9, 0, 0, 0, time.UTC),
		},
		{
			name:    "dst_spring_forward_preserves_local_clock",
			now:     time.Date(2026, 3, 4, 12, 0, 0, 0, ny), // Wed before US DST (2026-03-08)
			weekday: time.Monday,
			hour:    9,
			min:     0,
			want:    time.Date(2026, 3, 9, 9, 0, 0, 0, ny), // Monday 09:00 EDT
		},
		{
			name:    "dst_fall_back_preserves_local_clock",
			now:     time.Date(2026, 10, 28, 12, 0, 0, 0, ny), // Wed before US DST end (2026-11-01)
			weekday: time.Monday,
			hour:    9,
			min:     0,
			want:    time.Date(2026, 11, 2, 9, 0, 0, 0, ny), // Monday 09:00 EST
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := alerts.NextWeekly(tc.now, tc.weekday, tc.hour, tc.min)
			if !got.Equal(tc.want) || got.Location().String() != tc.want.Location().String() {
				t.Fatalf("NextWeekly(%v, %v, %02d:%02d) = %v (%s), want %v (%s)",
					tc.now, tc.weekday, tc.hour, tc.min,
					got, got.Location(), tc.want, tc.want.Location())
			}
			if !got.After(tc.now) {
				t.Fatalf("NextWeekly result %v is not strictly after %v", got, tc.now)
			}
		})
	}
}
