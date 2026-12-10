// Package collect turns read-only PBS reads into a versioned report.Report.
//
// This package is licensed MIT (see agent/LICENSE); it imports only the stdlib,
// shared/ wire and cadence packages, and the agent's own pbs package. It must
// never import server/ code.
//
// The whole value of Backwatch's "alert when the agent can't read PBS" rule
// begins here: if any PBS read fails, Build still returns a report, but with
// PBS.Reachable=false and a non-secret error, so the server learns the agent is
// alive but blind rather than seeing silence. Build never panics.
package collect

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"time"

	"github.com/TirsoTormo/backwatch/agent/internal/pbs"
	"github.com/TirsoTormo/backwatch/shared/cadence"
	"github.com/TirsoTormo/backwatch/shared/report"
)

// PBSReader is the read-only slice of PBS that Build needs. *pbs.Client
// satisfies it; tests can substitute a hand-written fake.
type PBSReader interface {
	Datastores(ctx context.Context) ([]pbs.Datastore, error)
	DatastoreUsage(ctx context.Context) ([]pbs.DatastoreUsage, error)
	Namespaces(ctx context.Context, store string) ([]string, error)
	Groups(ctx context.Context, store, ns string) ([]pbs.Group, error)
	Snapshots(ctx context.Context, store, ns string) ([]pbs.Snapshot, error)
	FailedBackupTasks(ctx context.Context) ([]pbs.Task, error)
}

// Options tunes a single Build.
type Options struct {
	// AgentID identifies the sending agent (informational on the wire).
	AgentID string
	// Node is the PBS node name recorded in PBSStatus.
	Node string
	// Anonymize, when true, hashes the identity fields that could reveal client
	// names before they leave the agent. See the package docs on Build for the
	// exact set of fields anonymized.
	Anonymize bool
}

// Build reads PBS through r and assembles a report.Report as of now.
//
// Success path: it sets ReportVersion, SentAt (now in UTC, RFC3339), AgentID,
// and PBS{Node, Reachable:true}. It walks datastores -> namespaces -> groups,
// matching each group's snapshots to compute RecentIntervalsSec (via
// cadence.IntervalsFromTimes), LastSnapshotAt/SizeBytes (newest snapshot), and
// LastVerifyState/At (newest snapshot carrying verify info). Datastore usage is
// mapped from DatastoreUsage; EstimatedFullAt is set only when PBS provided one.
// Failed backup tasks are mapped straight across.
//
// Failure path: if ANY PBS read returns an error, Build returns early with a
// report whose PBS = {Node, Reachable:false, Error: <non-secret message>} and
// empty datasets. The error string is the Go error's text; the pbs package
// never puts the token in its errors, so this is safe to send.
//
// Anonymization (when opts.Anonymize is true), applied to exactly these fields:
//   - Group.BackupID        -> anonHash (VM/CT/host IDs can name a client)
//   - Group.Namespace       -> anonHash, but the root namespace "" stays ""
//   - Datastore.Name        -> anonHash (store names can name a client)
//   - Group.Datastore       -> anonHash (same value, same mapping as above)
//
// NOT anonymized (deliberately, as they carry no client identity): BackupType
// (vm/ct/host), all timestamps and sizes, verify states, intervals, usage
// bytes, and FailedTask fields (UPID/Type/Status/EndTime — a UPID embeds the
// node and worker id, not a client name). anonHash is a stable, deterministic
// SHA-256 prefix, so the same input always maps to the same output across runs,
// letting the server track a group over time without ever learning its name.
func Build(ctx context.Context, r PBSReader, opts Options, now time.Time) report.Report {
	rep := report.Report{
		ReportVersion: report.Version,
		AgentID:       opts.AgentID,
		SentAt:        now.UTC().Format(time.RFC3339),
		PBS: report.PBSStatus{
			Node:      opts.Node,
			Reachable: true,
		},
		// Non-nil empty slices so the JSON carries [] rather than null, and so
		// the unreachable path and the empty-PBS path look the same on the wire.
		Datastores:  []report.Datastore{},
		Groups:      []report.Group{},
		FailedTasks: []report.FailedTask{},
		// TODO: computed server-side by diffing consecutive reports (Hito 2/3).
		DeletedSnapshotsSinceLast: 0,
	}

	// unreachable rebuilds rep as a minimal, Reachable=false report. Called the
	// moment any read errors, so a partial walk never ships half a dataset.
	unreachable := func(err error) report.Report {
		return report.Report{
			ReportVersion: report.Version,
			AgentID:       opts.AgentID,
			SentAt:        now.UTC().Format(time.RFC3339),
			PBS: report.PBSStatus{
				Node:      opts.Node,
				Reachable: false,
				Error:     err.Error(),
			},
			Datastores:  []report.Datastore{},
			Groups:      []report.Group{},
			FailedTasks: []report.FailedTask{},
		}
	}

	stores, err := r.Datastores(ctx)
	if err != nil {
		return unreachable(err)
	}

	usage, err := r.DatastoreUsage(ctx)
	if err != nil {
		return unreachable(err)
	}

	// NOTE: datastore usage (below) and the stores walked for groups (further
	// down) come from two separate PBS calls. If PBS ever returns a store in one
	// but not the other, a group could reference a datastore with no usage row,
	// or a usage row could name a store whose groups were never walked. The
	// server tolerates this today (it keys groups and datastores separately), but
	// TODO(verify): confirm the two endpoints list the same stores on a real PBS.
	for _, u := range usage {
		d := report.Datastore{
			Name:       maybeAnon(opts.Anonymize, u.Store),
			UsedBytes:  u.UsedBytes,
			TotalBytes: u.TotalBytes,
		}
		// Prefer a value PBS provides; never estimate here.
		// TODO: disk-fill estimation is a server-side concern (Hito 2/3).
		if u.EstimatedFullUnix > 0 {
			d.EstimatedFullAt = time.Unix(u.EstimatedFullUnix, 0).UTC().Format(time.RFC3339)
		}
		rep.Datastores = append(rep.Datastores, d)
	}

	for _, store := range stores {
		namespaces, err := r.Namespaces(ctx, store.Name)
		if err != nil {
			return unreachable(err)
		}
		for _, ns := range namespaces {
			groups, err := r.Groups(ctx, store.Name, ns)
			if err != nil {
				return unreachable(err)
			}
			snaps, err := r.Snapshots(ctx, store.Name, ns)
			if err != nil {
				return unreachable(err)
			}
			for _, g := range groups {
				rep.Groups = append(rep.Groups, buildGroup(opts, store.Name, ns, g, snaps))
			}
		}
	}

	tasks, err := r.FailedBackupTasks(ctx)
	if err != nil {
		return unreachable(err)
	}
	for _, t := range tasks {
		ft := report.FailedTask{
			UPID:   t.UPID,
			Type:   t.Type,
			Status: t.Status,
		}
		if t.EndTime > 0 {
			ft.EndTime = time.Unix(t.EndTime, 0).UTC().Format(time.RFC3339)
		}
		rep.FailedTasks = append(rep.FailedTasks, ft)
	}

	return rep
}

// buildGroup maps one PBS group plus its namespace's snapshots into a
// report.Group, deriving the newest-snapshot facts and the cadence intervals.
func buildGroup(opts Options, store, ns string, g pbs.Group, snaps []pbs.Snapshot) report.Group {
	out := report.Group{
		Datastore:  maybeAnon(opts.Anonymize, store),
		Namespace:  maybeAnonNS(opts.Anonymize, ns),
		BackupType: g.BackupType,
		BackupID:   maybeAnon(opts.Anonymize, g.BackupID),
	}

	var (
		times     []time.Time
		newest    *pbs.Snapshot
		newestVer *pbs.Snapshot // newest snapshot carrying a verify state
	)
	for i := range snaps {
		s := &snaps[i]
		if s.BackupType != g.BackupType || s.BackupID != g.BackupID {
			continue
		}
		out.SnapshotCount++
		t := time.Unix(s.BackupUnix, 0).UTC()
		times = append(times, t)
		if newest == nil || s.BackupUnix > newest.BackupUnix {
			newest = s
		}
		if s.Verify.State != "" {
			if newestVer == nil || s.BackupUnix > newestVer.BackupUnix {
				newestVer = s
			}
		}
	}

	out.RecentIntervalsSec = cadence.IntervalsFromTimes(times)

	if newest != nil {
		out.LastSnapshotAt = time.Unix(newest.BackupUnix, 0).UTC().Format(time.RFC3339)
		out.LastSnapshotSizeBytes = newest.SizeBytes
	}
	if newestVer != nil {
		out.LastVerifyState = newestVer.Verify.State
		out.LastVerifyAt = time.Unix(newestVer.BackupUnix, 0).UTC().Format(time.RFC3339)
	}

	return out
}

// maybeAnon returns anonHash(v) when on is true, else v unchanged.
func maybeAnon(on bool, v string) string {
	if !on {
		return v
	}
	return anonHash(v)
}

// maybeAnonNS anonymizes a namespace only when on is true and it is not the
// root namespace. The root namespace "" is kept as "" so the server can still
// tell root from a named namespace without learning its name.
func maybeAnonNS(on bool, ns string) string {
	if !on || ns == "" {
		return ns
	}
	return anonHash(ns)
}

// anonHash is a stable, deterministic one-way hash: the first 12 hex chars of
// the SHA-256 of v. Same input always yields the same output, so the server can
// follow a group across reports without ever recovering its real name.
func anonHash(v string) string {
	sum := sha256.Sum256([]byte(v))
	return hex.EncodeToString(sum[:])[:12]
}
