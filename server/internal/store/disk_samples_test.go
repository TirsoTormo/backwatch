package store

import (
	"context"
	"testing"
	"time"
)

func TestDiskSamplesAppendListPrune(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()

	agentID, err := s.AddAgent(ctx, "homelab", "hash")
	if err != nil {
		t.Fatalf("AddAgent: %v", err)
	}

	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	// Three samples for "tank" across three days, and one for "cold".
	for i, used := range []int64{100, 200, 300} {
		if err := s.AppendDiskSample(ctx, DiskSample{
			AgentID:       agentID,
			DatastoreName: "tank",
			UsedBytes:     used,
			TotalBytes:    1000,
			SampledAt:     toRFC3339(base.AddDate(0, 0, i)),
		}); err != nil {
			t.Fatalf("AppendDiskSample tank[%d]: %v", i, err)
		}
	}
	if err := s.AppendDiskSample(ctx, DiskSample{
		AgentID: agentID, DatastoreName: "cold", UsedBytes: 5, TotalBytes: 500,
		SampledAt: toRFC3339(base),
	}); err != nil {
		t.Fatalf("AppendDiskSample cold: %v", err)
	}

	// ListDiskSamples filters by datastore and orders oldest-first.
	tank, err := s.ListDiskSamples(ctx, agentID, "tank", base.AddDate(0, 0, -1))
	if err != nil {
		t.Fatalf("ListDiskSamples: %v", err)
	}
	if len(tank) != 3 {
		t.Fatalf("tank samples = %d, want 3", len(tank))
	}
	if tank[0].UsedBytes != 100 || tank[2].UsedBytes != 300 {
		t.Fatalf("samples not ordered oldest-first: %+v", tank)
	}

	// since filters out older samples.
	recent, err := s.ListDiskSamples(ctx, agentID, "tank", base.AddDate(0, 0, 1))
	if err != nil {
		t.Fatalf("ListDiskSamples since: %v", err)
	}
	if len(recent) != 2 {
		t.Fatalf("recent samples = %d, want 2 (days 1 and 2)", len(recent))
	}

	// Prune removes everything before day 2; one tank sample remains, cold gone.
	n, err := s.PruneDiskSamples(ctx, base.AddDate(0, 0, 2))
	if err != nil {
		t.Fatalf("PruneDiskSamples: %v", err)
	}
	if n != 3 {
		t.Fatalf("pruned = %d, want 3 (tank days 0,1 + cold day 0)", n)
	}
	left, err := s.ListDiskSamples(ctx, agentID, "tank", base.AddDate(0, 0, -10))
	if err != nil {
		t.Fatalf("ListDiskSamples after prune: %v", err)
	}
	if len(left) != 1 || left[0].UsedBytes != 300 {
		t.Fatalf("after prune tank = %+v, want only day-2 (used 300)", left)
	}
}

func TestAppendDiskSampleDefaultsTimestamp(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	agentID, err := s.AddAgent(ctx, "a", "h")
	if err != nil {
		t.Fatalf("AddAgent: %v", err)
	}
	before := time.Now().Add(-time.Second)
	if err := s.AppendDiskSample(ctx, DiskSample{AgentID: agentID, DatastoreName: "tank", UsedBytes: 1, TotalBytes: 2}); err != nil {
		t.Fatalf("AppendDiskSample: %v", err)
	}
	got, err := s.ListDiskSamples(ctx, agentID, "tank", before.Add(-time.Hour))
	if err != nil {
		t.Fatalf("ListDiskSamples: %v", err)
	}
	if len(got) != 1 || got[0].SampledAt == "" {
		t.Fatalf("expected one sample with a filled timestamp, got %+v", got)
	}
}
