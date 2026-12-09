package cadence

import (
	"testing"
	"time"
)

func TestMedianIntervalsSeconds(t *testing.T) {
	tests := []struct {
		name      string
		intervals []int64
		want      int64
		wantOK    bool
	}{
		{"empty", nil, 0, false},
		{"one interval", []int64{3600}, 0, false},
		{"two intervals (even) averages the pair", []int64{3600, 7200}, 5400, true},
		{"three intervals (odd) returns the middle", []int64{3600, 7200, 10800}, 7200, true},
		{"unsorted odd returns the middle after sort", []int64{10800, 3600, 7200}, 7200, true},
		{"four intervals (even) averages two middles", []int64{1000, 2000, 4000, 8000}, 3000, true},
		{"even average truncates toward zero", []int64{10, 10, 15, 20}, 12, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := MedianIntervalsSeconds(tt.intervals)
			if ok != tt.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tt.wantOK)
			}
			if ok && got != tt.want {
				t.Fatalf("median = %d, want %d", got, tt.want)
			}
		})
	}
}

func TestMedianIntervalsSecondsDoesNotMutateInput(t *testing.T) {
	in := []int64{10800, 3600, 7200}
	_, _ = MedianIntervalsSeconds(in)
	want := []int64{10800, 3600, 7200}
	for i := range want {
		if in[i] != want[i] {
			t.Fatalf("input mutated at %d: got %v, want %v", i, in, want)
		}
	}
}

func mustTime(t *testing.T, s string) time.Time {
	t.Helper()
	tm, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatalf("parse %q: %v", s, err)
	}
	return tm
}

func TestIntervalsFromTimes(t *testing.T) {
	t.Run("fewer than two times yields empty", func(t *testing.T) {
		if got := IntervalsFromTimes(nil); len(got) != 0 {
			t.Fatalf("nil: got %v, want empty", got)
		}
		one := []time.Time{mustTime(t, "2026-01-01T00:00:00Z")}
		if got := IntervalsFromTimes(one); len(got) != 0 {
			t.Fatalf("one: got %v, want empty", got)
		}
	})

	t.Run("unsorted input yields newest-first intervals", func(t *testing.T) {
		// Daily snapshots given out of order.
		times := []time.Time{
			mustTime(t, "2026-01-02T00:00:00Z"),
			mustTime(t, "2026-01-04T00:00:00Z"),
			mustTime(t, "2026-01-01T00:00:00Z"),
			mustTime(t, "2026-01-03T00:00:00Z"),
		}
		got := IntervalsFromTimes(times)
		want := []int64{86400, 86400, 86400}
		if len(got) != len(want) {
			t.Fatalf("len = %d, want %d (%v)", len(got), len(want), got)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("interval[%d] = %d, want %d", i, got[i], want[i])
			}
		}
	})

	t.Run("newest-first ordering with varying gaps", func(t *testing.T) {
		// Newest 00:00; gap to previous should be the first interval.
		times := []time.Time{
			mustTime(t, "2026-01-01T00:00:00Z"), // newest
			mustTime(t, "2026-01-01T00:00:00Z").Add(-1 * time.Hour),
			mustTime(t, "2026-01-01T00:00:00Z").Add(-1*time.Hour - 30*time.Minute),
		}
		got := IntervalsFromTimes(times)
		want := []int64{3600, 1800}
		if len(got) != len(want) {
			t.Fatalf("len = %d, want %d (%v)", len(got), len(want), got)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("interval[%d] = %d, want %d", i, got[i], want[i])
			}
		}
	})

	t.Run("more than ten snapshots uses only the newest ten", func(t *testing.T) {
		base := mustTime(t, "2026-01-01T00:00:00Z")
		var times []time.Time
		// 15 snapshots, one hour apart, inserted oldest-first.
		for i := 0; i < 15; i++ {
			times = append(times, base.Add(time.Duration(i)*time.Hour))
		}
		got := IntervalsFromTimes(times)
		if len(got) != 9 {
			t.Fatalf("len = %d, want 9", len(got))
		}
		for i, v := range got {
			if v != 3600 {
				t.Fatalf("interval[%d] = %d, want 3600", i, v)
			}
		}
	})

	t.Run("intervals are non-negative even with duplicate times", func(t *testing.T) {
		tm := mustTime(t, "2026-01-01T00:00:00Z")
		times := []time.Time{tm, tm, tm}
		got := IntervalsFromTimes(times)
		for i, v := range got {
			if v < 0 {
				t.Fatalf("interval[%d] = %d, want >= 0", i, v)
			}
		}
	})
}

func TestClassify(t *testing.T) {
	tests := []struct {
		name        string
		age         time.Duration
		cadence     time.Duration
		margin      time.Duration
		haveCadence bool
		want        State
	}{
		{"no cadence learns", 99 * time.Hour, 0, 0, false, LEARNING},
		{"no cadence ignores age", 0, 0, 0, false, LEARNING},
		{"ok: 65m under 75m+5m", 65 * time.Minute, 60 * time.Minute, 5 * time.Minute, true, OK},
		{"late: 90m under 120m", 90 * time.Minute, 60 * time.Minute, 5 * time.Minute, true, LATE},
		{"failed: 130m at or over 120m", 130 * time.Minute, 60 * time.Minute, 5 * time.Minute, true, FAILED},
		{"failed boundary: exactly 120m", 120 * time.Minute, 60 * time.Minute, 5 * time.Minute, true, FAILED},
		{"ok boundary: just under 1.25c+margin", 80*time.Minute - time.Nanosecond, 60 * time.Minute, 5 * time.Minute, true, OK},
		{"late at exactly 1.25c+margin", 80 * time.Minute, 60 * time.Minute, 5 * time.Minute, true, LATE},
		{"ok with zero margin just under 1.25c", 75*time.Minute - time.Nanosecond, 60 * time.Minute, 0, true, OK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Classify(tt.age, tt.cadence, tt.margin, tt.haveCadence); got != tt.want {
				t.Fatalf("Classify = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestStateStringValues(t *testing.T) {
	cases := map[State]string{
		OK:       "ok",
		LATE:     "late",
		FAILED:   "failed",
		LEARNING: "learning",
	}
	for s, want := range cases {
		if string(s) != want {
			t.Fatalf("state %v = %q, want %q", s, string(s), want)
		}
	}
}
