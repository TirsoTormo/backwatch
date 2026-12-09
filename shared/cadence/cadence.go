// Package cadence holds the pure math behind Backwatch's "missing backup" rule:
// learning a backup group's cadence from recent snapshots, and classifying its
// age against that cadence into a state (OK/LATE/FAILED/LEARNING).
//
// This package is licensed MIT (see shared/LICENSE) so the MIT-licensed agent
// can depend on it without touching AGPL server code; the server imports it too.
// Keep it free of agent- or server-specific logic and free of I/O: it is pure
// functions over times and durations, with no knowledge of PBS or the wire format.
package cadence

import (
	"sort"
	"time"
)

// maxSnapshots is how many of the newest snapshots feed cadence learning.
// With N snapshots we get N-1 intervals, so this caps intervals at 9.
const maxSnapshots = 10

// MedianIntervalsSeconds returns the median of the given intervals (in seconds)
// and whether a median could be computed. It reports ok=false when there are
// fewer than 2 intervals, which corresponds to fewer than 3 snapshots: a single
// gap is too thin to call a cadence.
//
// For an even count the result is the average of the two middle values, using
// integer division (truncation toward zero). Seconds resolution is plenty for a
// backup cadence measured in hours or days, so the dropped fractional second is
// irrelevant. The input slice is not modified.
func MedianIntervalsSeconds(intervals []int64) (int64, bool) {
	if len(intervals) < 2 {
		return 0, false
	}

	sorted := make([]int64, len(intervals))
	copy(sorted, intervals)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })

	n := len(sorted)
	if n%2 == 1 {
		return sorted[n/2], true
	}
	return (sorted[n/2-1] + sorted[n/2]) / 2, true
}

// IntervalsFromTimes takes snapshot times in any order, keeps the newest
// maxSnapshots of them, and returns the gaps between consecutive snapshots in
// seconds, newest-first. With the newest 10 snapshots that is up to 9 intervals.
// Fewer than 2 times yields an empty slice. Gaps are always non-negative; equal
// timestamps produce a zero gap.
func IntervalsFromTimes(times []time.Time) []int64 {
	if len(times) < 2 {
		return nil
	}

	sorted := make([]time.Time, len(times))
	copy(sorted, times)
	// Descending: newest first.
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].After(sorted[j]) })

	if len(sorted) > maxSnapshots {
		sorted = sorted[:maxSnapshots]
	}

	intervals := make([]int64, 0, len(sorted)-1)
	for i := 0; i+1 < len(sorted); i++ {
		gap := int64(sorted[i].Sub(sorted[i+1]) / time.Second)
		if gap < 0 {
			gap = 0
		}
		intervals = append(intervals, gap)
	}
	return intervals
}

// State is a backup group's health against its learned cadence.
type State string

const (
	// OK means the newest snapshot is recent enough for the cadence.
	OK State = "ok"
	// LATE means a backup is overdue but not yet far enough gone to call failed.
	LATE State = "late"
	// FAILED means the group is at least two cadences stale: a backup is missing.
	FAILED State = "failed"
	// LEARNING means there is not enough history to know the cadence yet.
	LEARNING State = "learning"
)

// Classify maps a group's age (time since its newest snapshot) against its
// learned cadence into a State. margin absorbs normal jitter in schedules so a
// slightly late run does not immediately alarm.
//
//   - haveCadence == false            -> LEARNING (age is ignored)
//   - age < 1.25*cadence + margin     -> OK
//   - age < 2*cadence                 -> LATE
//   - otherwise                       -> FAILED
//
// Boundaries are exclusive on the OK/LATE edges: age exactly at 1.25*cadence+margin
// is LATE, and age exactly at 2*cadence is FAILED. The 1.25 factor is applied as
// cadence*5/4 to avoid float rounding.
func Classify(age, cadence, margin time.Duration, haveCadence bool) State {
	if !haveCadence {
		return LEARNING
	}
	if age < cadence*5/4+margin {
		return OK
	}
	if age < cadence*2 {
		return LATE
	}
	return FAILED
}
