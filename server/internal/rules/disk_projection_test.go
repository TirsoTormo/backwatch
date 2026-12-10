package rules

import (
	"testing"
	"time"

	"github.com/TirsoTormo/backwatch/server/internal/store"
)

func sample(used, total int64, at time.Time) store.DiskSample {
	return store.DiskSample{UsedBytes: used, TotalBytes: total, SampledAt: at.UTC().Format(time.RFC3339)}
}

func TestProjectDiskFull(t *testing.T) {
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	day := func(n int) time.Time { return base.AddDate(0, 0, n) }
	now := day(2)

	tests := []struct {
		name     string
		samples  []store.DiskSample
		wantOK   bool
		wantFull time.Time // only checked when wantOK
		tolHours float64
	}{
		{
			name: "steady linear growth projects a future full date",
			// 100/day growth, total 1000, latest used 300 at day 2 -> full day ~9.
			samples: []store.DiskSample{
				sample(100, 1000, day(0)),
				sample(200, 1000, day(1)),
				sample(300, 1000, day(2)),
			},
			wantOK:   true,
			wantFull: day(9),
			tolHours: 1,
		},
		{
			name: "flat usage never fills",
			samples: []store.DiskSample{
				sample(500, 1000, day(0)),
				sample(500, 1000, day(1)),
				sample(500, 1000, day(2)),
			},
			wantOK: false,
		},
		{
			name: "shrinking usage never fills",
			samples: []store.DiskSample{
				sample(300, 1000, day(0)),
				sample(200, 1000, day(1)),
				sample(100, 1000, day(2)),
			},
			wantOK: false,
		},
		{
			name: "too few samples",
			samples: []store.DiskSample{
				sample(100, 1000, day(0)),
				sample(300, 1000, day(2)),
			},
			wantOK: false,
		},
		{
			name: "span too short (under 6h)",
			samples: []store.DiskSample{
				sample(100, 1000, base),
				sample(200, 1000, base.Add(time.Hour)),
				sample(300, 1000, base.Add(2*time.Hour)),
			},
			wantOK: false,
		},
		{
			name: "already full yields no future estimate",
			samples: []store.DiskSample{
				sample(900, 1000, day(0)),
				sample(1000, 1000, day(1)),
				sample(1100, 1000, day(2)),
			},
			wantOK: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := projectDiskFull(tc.samples, now)
			if ok != tc.wantOK {
				t.Fatalf("ok = %v, want %v (got full=%v)", ok, tc.wantOK, got)
			}
			if !tc.wantOK {
				return
			}
			diff := got.Sub(tc.wantFull)
			if diff < 0 {
				diff = -diff
			}
			if diff.Hours() > tc.tolHours {
				t.Fatalf("full = %s, want ~%s (±%gh)", got.Format(time.RFC3339), tc.wantFull.Format(time.RFC3339), tc.tolHours)
			}
		})
	}
}
