// Package report defines the versioned contract the agent sends to the server.
//
// This package is licensed MIT (see shared/LICENSE) so the MIT-licensed agent
// can depend on it without touching AGPL server code. The server may import it
// too. Keep this package free of agent- or server-specific logic.
//
// Contract rules:
//   - Only metadata travels in a Report: timestamps, sizes, states, counts.
//     Never backup contents, file paths, or anything that could leak data.
//   - The wire format is versioned by Version. Bump it on any breaking change
//     and keep the server able to reject unknown versions with a clear error.
package report

// Version is the current report schema version. Start at 1; bump on any
// breaking change to the wire format.
const Version = 1

// Report is the payload an agent POSTs to the server on every poll (~5m).
type Report struct {
	// ReportVersion mirrors Version at send time so the server can reject or
	// adapt to reports it does not understand.
	ReportVersion int `json:"report_version"`

	// AgentID identifies the sending agent. The server also derives the agent
	// from its auth token; this field is informational.
	AgentID string `json:"agent_id"`

	// SentAt is the agent's wall clock when the report was built (RFC 3339).
	// Do not use it to age snapshots: clocks drift. Use PBS timestamps for that.
	SentAt string `json:"sent_at"`

	// PBS reports whether the agent could read PBS at all. When Reachable is
	// false the server must treat it as an alert condition, never as silence.
	PBS PBSStatus `json:"pbs"`

	Datastores []Datastore `json:"datastores"`
	Groups     []Group     `json:"groups"`

	// FailedTasks are PBS tasks that ended in error since the last report.
	FailedTasks []FailedTask `json:"failed_tasks"`

	// DeletedSnapshotsSinceLast is the count of snapshots that disappeared
	// since the previous report, used for mass-deletion anomaly detection.
	DeletedSnapshotsSinceLast int `json:"deleted_snapshots_since_last"`
}

// PBSStatus captures whether PBS was readable and, if not, why.
type PBSStatus struct {
	Node      string `json:"node"`
	Reachable bool   `json:"reachable"`
	// Error is a human-readable reason when Reachable is false (revoked token,
	// PBS down, changed TLS fingerprint, ...). Must never contain secrets.
	Error string `json:"error,omitempty"`
}

// Datastore is one PBS datastore's usage snapshot.
type Datastore struct {
	Name       string `json:"name"`
	UsedBytes  int64  `json:"used_bytes"`
	TotalBytes int64  `json:"total_bytes"`
	// EstimatedFullAt is an RFC 3339 timestamp when the store is projected to
	// fill. Empty when unknown. Prefer a value PBS provides over our own guess.
	EstimatedFullAt string `json:"estimated_full_at,omitempty"`
}

// Group is one backup group (a VM, container, or host) within a namespace.
// A group is identified by (Datastore, Namespace, BackupType, BackupID).
type Group struct {
	Datastore string `json:"datastore"`
	// Namespace is the PBS namespace; empty string is the root namespace.
	Namespace  string `json:"namespace"`
	BackupType string `json:"backup_type"` // vm | ct | host
	BackupID   string `json:"backup_id"`

	// SnapshotCount is the number of snapshots PBS currently has for this group,
	// used by the server to detect mass deletion between consecutive reports.
	// No omitempty on purpose: a zero count (a group that dropped to no
	// snapshots) is the signal, so it must always appear on the wire.
	SnapshotCount int `json:"snapshot_count"`

	// LastSnapshotAt is the PBS timestamp of the newest snapshot (RFC 3339).
	LastSnapshotAt        string `json:"last_snapshot_at,omitempty"`
	LastSnapshotSizeBytes int64  `json:"last_snapshot_size_bytes,omitempty"`

	// RecentIntervalsSec holds the gaps (seconds) between the most recent
	// snapshots, newest first, for cadence learning on the server. The agent
	// sends raw intervals; the server computes the median cadence so the rule
	// can evolve without re-releasing agents.
	RecentIntervalsSec []int64 `json:"recent_intervals_sec,omitempty"`

	// LastVerifyState is PBS's verification result for the newest verified
	// snapshot: "ok", "failed", or "" when none has been verified.
	LastVerifyState string `json:"last_verify_state,omitempty"`
	LastVerifyAt    string `json:"last_verify_at,omitempty"`
}

// FailedTask is a PBS task that ended in error.
type FailedTask struct {
	UPID    string `json:"upid"`
	Type    string `json:"type"`
	Status  string `json:"status"`
	EndTime string `json:"endtime,omitempty"`
}
