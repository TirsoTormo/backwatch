package rules_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/TirsoTormo/backwatch/server/internal/rules"
	"github.com/TirsoTormo/backwatch/server/internal/store"
)

// When PBS supplies no estimate, Conditions projects a fill date from the usage
// samples and fires disk_horizon if the projection lands within DiskHorizon.
func TestConditions_ProjectsDiskHorizonFromSamples(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	st, agentID := openTestStore(t)
	ctx := context.Background()

	// total 1400, growing 100/day; at now used=1000 (71%, so no disk_full),
	// projected full ~4 days out -> within the 14d horizon.
	if err := st.UpsertDatastore(ctx, store.Datastore{
		AgentID:    agentID,
		Name:       "tank",
		UsedBytes:  sql.NullInt64{Int64: 1000, Valid: true},
		TotalBytes: sql.NullInt64{Int64: 1400, Valid: true},
		// EstimatedFullAt intentionally empty: the server must project it.
	}); err != nil {
		t.Fatalf("UpsertDatastore: %v", err)
	}
	for i, used := range []int64{800, 900, 1000} {
		at := now.AddDate(0, 0, i-2) // now-2d, now-1d, now
		if err := st.AppendDiskSample(ctx, store.DiskSample{
			AgentID: agentID, DatastoreName: "tank", UsedBytes: used, TotalBytes: 1400,
			SampledAt: at.UTC().Format(time.RFC3339),
		}); err != nil {
			t.Fatalf("AppendDiskSample[%d]: %v", i, err)
		}
	}

	eng := rules.New(st)
	conds, err := eng.Conditions(ctx, agentID, now)
	if err != nil {
		t.Fatalf("Conditions: %v", err)
	}

	var gotHorizon, gotFull bool
	for _, c := range conds {
		switch c.Kind {
		case "disk_horizon":
			gotHorizon = true
		case "disk_full":
			gotFull = true
		}
	}
	if !gotHorizon {
		t.Fatalf("expected disk_horizon from projection, got conds=%+v", conds)
	}
	if gotFull {
		t.Fatalf("did not expect disk_full at 71%% usage, got conds=%+v", conds)
	}
}

// With flat usage, no estimate is projected and disk_horizon does not fire.
func TestConditions_FlatUsageNoHorizon(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	st, agentID := openTestStore(t)
	ctx := context.Background()

	if err := st.UpsertDatastore(ctx, store.Datastore{
		AgentID:    agentID,
		Name:       "tank",
		UsedBytes:  sql.NullInt64{Int64: 500, Valid: true},
		TotalBytes: sql.NullInt64{Int64: 1400, Valid: true},
	}); err != nil {
		t.Fatalf("UpsertDatastore: %v", err)
	}
	for i := 0; i < 3; i++ {
		at := now.AddDate(0, 0, i-2)
		if err := st.AppendDiskSample(ctx, store.DiskSample{
			AgentID: agentID, DatastoreName: "tank", UsedBytes: 500, TotalBytes: 1400,
			SampledAt: at.UTC().Format(time.RFC3339),
		}); err != nil {
			t.Fatalf("AppendDiskSample: %v", err)
		}
	}

	conds, err := rules.New(st).Conditions(ctx, agentID, now)
	if err != nil {
		t.Fatalf("Conditions: %v", err)
	}
	for _, c := range conds {
		if c.Kind == "disk_horizon" {
			t.Fatalf("flat usage should not project a horizon, got %+v", conds)
		}
	}
}
