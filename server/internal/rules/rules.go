// Package rules implements the Backwatch rule engine.
//
// It evaluates stored metadata for an agent's backup groups and datastores
// against configurable thresholds to compute per-group health states
// (ok/late/failed/learning) and active dashboard conditions.
package rules

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/TirsoTormo/backwatch/server/internal/store"
	"github.com/TirsoTormo/backwatch/shared/cadence"
)

const sizeHistoryWindow = 20

// Severity classifies how urgent a Condition is.
type Severity string

const (
	SeverityInfo     Severity = "info"
	SeverityWarning  Severity = "warning"
	SeverityCritical Severity = "critical"
)

// Condition represents an active problem detected by the rule engine for the
// dashboard and alert engine. Messages contain metadata only (never file paths
// or backup contents).
type Condition struct {
	Kind      string
	Severity  Severity
	GroupID   int64  // 0 when not group-scoped
	Datastore string // set for disk conditions
	Message   string
}

// Engine evaluates group cadence, verification, size anomalies, mass deletions,
// and datastore usage/horizon for a single agent.
type Engine struct {
	Store          *store.Store
	Margin         time.Duration // default 5 * time.Minute
	VerifyStale    time.Duration // default 7 * 24 * time.Hour
	DiskHorizon    time.Duration // default 14 * 24 * time.Hour
	DiskProjWindow time.Duration // default 14 * 24 * time.Hour; history used to fit the fill-date trend
	DiskUsageFrac  float64       // default 0.90 (usage > 90%)
	SizeDropFrac   float64       // default 0.50 (newest < 50% of median)
	MassDeleteAbs  int64         // default 10  (> 10 snapshots)
	MassDeleteFrac float64       // default 0.50 (> 50% of previous)
}

// New returns an Engine configured with the default thresholds from DECISIONS.md.
func New(st *store.Store) *Engine {
	return &Engine{
		Store:          st,
		Margin:         5 * time.Minute,
		VerifyStale:    7 * 24 * time.Hour,
		DiskHorizon:    14 * 24 * time.Hour,
		DiskProjWindow: 14 * 24 * time.Hour,
		DiskUsageFrac:  0.90,
		SizeDropFrac:   0.50,
		MassDeleteAbs:  10,
		MassDeleteFrac: 0.50,
	}
}

type groupStateUpdate struct {
	groupID int64
	state   string
}

// Evaluate implements ingest.Evaluator. It computes each group's state and
// persists it when it changed, then discards conditions. Returns an error only
// on a store failure.
func (e *Engine) Evaluate(ctx context.Context, agentID int64, now time.Time) error {
	_, updates, err := e.evaluate(ctx, agentID, now)
	if err != nil {
		return err
	}
	for _, u := range updates {
		if err := e.Store.SetGroupState(ctx, u.groupID, u.state, now); err != nil {
			return err
		}
	}
	return nil
}

// Conditions recomputes read-only and returns all current conditions for the
// dashboard without writing to the store.
func (e *Engine) Conditions(ctx context.Context, agentID int64, now time.Time) ([]Condition, error) {
	conds, _, err := e.evaluate(ctx, agentID, now)
	if err != nil {
		return nil, err
	}
	return conds, nil
}

func (e *Engine) evaluate(ctx context.Context, agentID int64, now time.Time) ([]Condition, []groupStateUpdate, error) {
	groups, err := e.Store.ListGroupsByAgent(ctx, agentID)
	if err != nil {
		return nil, nil, err
	}

	var conds []Condition
	var updates []groupStateUpdate

	for _, g := range groups {
		state, groupConds, err := e.evalGroup(ctx, g, now)
		if err != nil {
			return nil, nil, err
		}
		conds = append(conds, groupConds...)
		if string(state) != g.State.String {
			updates = append(updates, groupStateUpdate{
				groupID: g.ID,
				state:   string(state),
			})
		}
	}

	datastores, err := e.Store.ListDatastores(ctx)
	if err != nil {
		return nil, nil, err
	}
	for _, d := range datastores {
		if d.AgentID != agentID {
			continue
		}
		// PBS supplies no fill-date estimate, so project one from the usage
		// history when PBS (or a future source) hasn't already set one.
		if !d.EstimatedFullAt.Valid || d.EstimatedFullAt.String == "" {
			since := now.Add(-e.DiskProjWindow)
			samples, err := e.Store.ListDiskSamples(ctx, agentID, d.Name, since)
			if err != nil {
				return nil, nil, err
			}
			if full, ok := projectDiskFull(samples, now); ok {
				d.EstimatedFullAt = sql.NullString{String: full.UTC().Format(time.RFC3339), Valid: true}
			}
		}
		conds = append(conds, e.evalDatastore(d, now)...)
	}

	return conds, updates, nil
}

func (e *Engine) evalGroup(ctx context.Context, g store.Group, now time.Time) (cadence.State, []Condition, error) {
	var conds []Condition
	label := groupLabel(g)

	state, age := e.classifyGroup(g, now)
	switch state {
	case cadence.LATE:
		conds = append(conds, Condition{
			Kind:     "late",
			Severity: SeverityWarning,
			GroupID:  g.ID,
			Message:  fmt.Sprintf("%s backup is late (last snapshot %s ago)", label, age.Round(time.Minute)),
		})
	case cadence.FAILED:
		conds = append(conds, Condition{
			Kind:     "failed",
			Severity: SeverityCritical,
			GroupID:  g.ID,
			Message:  fmt.Sprintf("%s backup failed/missing (last snapshot %s ago)", label, age.Round(time.Minute)),
		})
	}

	if g.SnapshotCount.Valid && g.SnapshotCount.Int64 > 0 {
		if c, ok := e.evalVerify(g, label, now); ok {
			conds = append(conds, c)
		}
	}

	sizes, err := e.Store.RecentSizes(ctx, g.ID, sizeHistoryWindow)
	if err != nil {
		return "", nil, err
	}
	if c, ok := e.evalSizeDrop(g.ID, label, sizes); ok {
		conds = append(conds, c)
	}

	if c, ok := e.evalMassDeletion(g, label); ok {
		conds = append(conds, c)
	}

	return state, conds, nil
}

func (e *Engine) classifyGroup(g store.Group, now time.Time) (cadence.State, time.Duration) {
	if g.SnapshotCount.Valid && g.SnapshotCount.Int64 < 3 {
		return cadence.LEARNING, 0
	}
	if !g.LastSnapshotAt.Valid || g.LastSnapshotAt.String == "" {
		return cadence.LEARNING, 0
	}
	lastSnap, err := time.Parse(time.RFC3339, g.LastSnapshotAt.String)
	if err != nil {
		return cadence.LEARNING, 0
	}

	var cadenceSec int64
	var haveCadence bool
	if g.PinnedIntervalSec.Valid {
		cadenceSec = g.PinnedIntervalSec.Int64
		haveCadence = true
	} else if g.RecentIntervalsJSON.Valid && g.RecentIntervalsJSON.String != "" {
		var intervals []int64
		if err := json.Unmarshal([]byte(g.RecentIntervalsJSON.String), &intervals); err == nil {
			cadenceSec, haveCadence = cadence.MedianIntervalsSeconds(intervals)
		}
	}

	if !haveCadence {
		return cadence.LEARNING, 0
	}

	age := now.Sub(lastSnap)
	cadenceDur := time.Duration(cadenceSec) * time.Second
	return cadence.Classify(age, cadenceDur, e.Margin, true), age
}

func (e *Engine) evalVerify(g store.Group, label string, now time.Time) (Condition, bool) {
	if g.LastVerifyState.Valid && g.LastVerifyState.String == "failed" {
		return Condition{
			Kind:     "verify_failed",
			Severity: SeverityCritical,
			GroupID:  g.ID,
			Message:  fmt.Sprintf("%s last verification failed", label),
		}, true
	}
	if !g.LastVerifyAt.Valid || g.LastVerifyAt.String == "" {
		return Condition{
			Kind:     "verify_stale",
			Severity: SeverityWarning,
			GroupID:  g.ID,
			Message:  fmt.Sprintf("%s has never been verified", label),
		}, true
	}
	verifyAt, err := time.Parse(time.RFC3339, g.LastVerifyAt.String)
	if err != nil {
		return Condition{
			Kind:     "verify_stale",
			Severity: SeverityWarning,
			GroupID:  g.ID,
			Message:  fmt.Sprintf("%s verification timestamp unavailable", label),
		}, true
	}
	if now.Sub(verifyAt) > e.VerifyStale {
		days := int(now.Sub(verifyAt).Hours() / 24)
		return Condition{
			Kind:     "verify_stale",
			Severity: SeverityWarning,
			GroupID:  g.ID,
			Message:  fmt.Sprintf("%s last verified %dd ago", label, days),
		}, true
	}
	return Condition{}, false
}

func (e *Engine) evalSizeDrop(groupID int64, label string, sizes []int64) (Condition, bool) {
	// RecentSizes returns newest first; require at least 3 prior samples.
	if len(sizes) < 4 {
		return Condition{}, false
	}
	newest := sizes[0]
	med := median(sizes[1:])
	if newest > 0 && med > 0 && float64(newest) < e.SizeDropFrac*float64(med) {
		dropPct := int(math.Round((1.0 - float64(newest)/float64(med)) * 100))
		return Condition{
			Kind:     "size_drop",
			Severity: SeverityWarning,
			GroupID:  groupID,
			Message:  fmt.Sprintf("%s newest snapshot is %d%% smaller than recent median", label, dropPct),
		}, true
	}
	return Condition{}, false
}

func (e *Engine) evalMassDeletion(g store.Group, label string) (Condition, bool) {
	if !g.SnapshotCount.Valid || !g.PrevSnapshotCount.Valid {
		return Condition{}, false
	}
	prev := g.PrevSnapshotCount.Int64
	curr := g.SnapshotCount.Int64
	dropped := prev - curr
	if dropped > 0 && (dropped > e.MassDeleteAbs || (prev > 0 && float64(dropped) > e.MassDeleteFrac*float64(prev))) {
		return Condition{
			Kind:     "mass_deletion",
			Severity: SeverityCritical,
			GroupID:  g.ID,
			Message:  fmt.Sprintf("%s snapshot count dropped from %d to %d (-%d)", label, prev, curr, dropped),
		}, true
	}
	return Condition{}, false
}

func (e *Engine) evalDatastore(d store.Datastore, now time.Time) []Condition {
	var conds []Condition

	if d.UsedBytes.Valid && d.TotalBytes.Valid && d.TotalBytes.Int64 > 0 {
		usage := float64(d.UsedBytes.Int64) / float64(d.TotalBytes.Int64)
		if usage > e.DiskUsageFrac {
			pct := int(math.Round(usage * 100))
			conds = append(conds, Condition{
				Kind:      "disk_full",
				Severity:  SeverityCritical,
				Datastore: d.Name,
				Message:   fmt.Sprintf("datastore %s is %d%% used", d.Name, pct),
			})
		}
	}

	if d.EstimatedFullAt.Valid && d.EstimatedFullAt.String != "" {
		if fullAt, err := time.Parse(time.RFC3339, d.EstimatedFullAt.String); err == nil {
			untilFull := fullAt.Sub(now)
			if untilFull >= 0 && untilFull <= e.DiskHorizon {
				days := int(math.Ceil(untilFull.Hours() / 24))
				conds = append(conds, Condition{
					Kind:      "disk_horizon",
					Severity:  SeverityWarning,
					Datastore: d.Name,
					Message:   fmt.Sprintf("datastore %s estimated full in %dd (%s)", d.Name, days, fullAt.UTC().Format("2006-01-02")),
				})
			}
		}
	}

	return conds
}

func groupLabel(g store.Group) string {
	if g.Namespace != "" {
		return fmt.Sprintf("%s [%s] %s/%s", g.Datastore, g.Namespace, g.BackupType, g.BackupID)
	}
	return fmt.Sprintf("%s %s/%s", g.Datastore, g.BackupType, g.BackupID)
}

func median(vals []int64) int64 {
	if len(vals) == 0 {
		return 0
	}
	sorted := make([]int64, len(vals))
	copy(sorted, vals)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })

	n := len(sorted)
	if n%2 == 1 {
		return sorted[n/2]
	}
	return (sorted[n/2-1] + sorted[n/2]) / 2
}
