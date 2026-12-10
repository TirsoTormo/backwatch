package rules

import (
	"time"

	"github.com/TirsoTormo/backwatch/server/internal/store"
)

const (
	// diskProjMinSamples is the fewest usage points needed before a trend is
	// trustworthy enough to project a fill date.
	diskProjMinSamples = 3
	// diskProjMinSpan is the shortest time the samples must cover; a burst of
	// points over a few minutes says nothing about a long-term trend.
	diskProjMinSpan = 6 * time.Hour
)

// projectDiskFull fits a least-squares line through a datastore's usage samples
// (oldest first) and projects when used will reach total. It returns ok=false
// when there are too few samples, they span too little time, usage is flat or
// shrinking, or the datastore is already full. PBS gives no estimate, so this is
// the sole source of a fill-date projection.
func projectDiskFull(samples []store.DiskSample, now time.Time) (time.Time, bool) {
	if len(samples) < diskProjMinSamples {
		return time.Time{}, false
	}

	t0, err := time.Parse(time.RFC3339, samples[0].SampledAt)
	if err != nil {
		return time.Time{}, false
	}
	last, err := time.Parse(time.RFC3339, samples[len(samples)-1].SampledAt)
	if err != nil {
		return time.Time{}, false
	}
	if last.Sub(t0) < diskProjMinSpan {
		return time.Time{}, false
	}

	// Least-squares fit of used (y) against seconds since the first sample (x).
	var n, sumX, sumY, sumXY, sumXX float64
	for _, s := range samples {
		ts, err := time.Parse(time.RFC3339, s.SampledAt)
		if err != nil {
			return time.Time{}, false
		}
		x := ts.Sub(t0).Seconds()
		y := float64(s.UsedBytes)
		n++
		sumX += x
		sumY += y
		sumXY += x * y
		sumXX += x * x
	}

	denom := n*sumXX - sumX*sumX
	if denom == 0 {
		return time.Time{}, false
	}
	slope := (n*sumXY - sumX*sumY) / denom // bytes per second
	if slope <= 0 {
		return time.Time{}, false
	}
	intercept := (sumY - slope*sumX) / n

	total := float64(samples[len(samples)-1].TotalBytes)
	crossX := (total - intercept) / slope // seconds since t0 when used == total
	full := t0.Add(time.Duration(crossX * float64(time.Second)))
	if !full.After(now) {
		return time.Time{}, false
	}
	return full, true
}
