package pbs

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
)

// The structs below are the pbs package's own internal shapes, not the wire
// types in shared/report. A later task maps these into a report.
//
// Field names marked TODO(verify) could not be confirmed without a real PBS;
// the fake PBS (agent/internal/pbs/fakepbs) returns the same shapes so parsing
// is internally consistent. See docs/pbs-api-notes.md "Assumed shapes".

// Datastore is one PBS datastore.
type Datastore struct {
	Name    string
	Comment string
}

// DatastoreUsage is one datastore's capacity usage.
type DatastoreUsage struct {
	Store      string
	UsedBytes  int64
	TotalBytes int64
	AvailBytes int64
	// EstimatedFullUnix is PBS's own projected fill time (unix seconds), 0 when
	// absent. Preferred over computing our own later.
	EstimatedFullUnix int64
}

// Group is one backup group within a namespace.
type Group struct {
	BackupType     string // vm | ct | host
	BackupID       string
	LastBackupUnix int64 // unix seconds of the newest snapshot, 0 when unknown
	BackupCount    int
}

// VerifyState is a snapshot's verification outcome, empty when never verified.
type VerifyState struct {
	State string // "ok" | "failed" | ...
	UPID  string
}

// Snapshot is one backup snapshot within a namespace.
type Snapshot struct {
	BackupType string
	BackupID   string
	BackupUnix int64 // unix seconds
	SizeBytes  int64
	Verify     VerifyState
}

// Task is a PBS worker task.
type Task struct {
	UPID    string
	Type    string
	Status  string
	EndTime int64 // unix seconds, 0 when still running
}

// Datastores lists the datastores PBS exposes.
func (c *Client) Datastores(ctx context.Context) ([]Datastore, error) {
	data, err := c.get(ctx, "/admin/datastore")
	if err != nil {
		return nil, err
	}
	var raw []struct {
		// TODO(verify): confirm the datastore name field is "store" (vs "name").
		Store   string `json:"store"`
		Comment string `json:"comment"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("pbs: decode datastores: %w", err)
	}
	out := make([]Datastore, len(raw))
	for i, d := range raw {
		out[i] = Datastore{Name: d.Store, Comment: d.Comment}
	}
	return out, nil
}

// DatastoreUsage lists per-datastore capacity usage.
func (c *Client) DatastoreUsage(ctx context.Context) ([]DatastoreUsage, error) {
	data, err := c.get(ctx, "/status/datastore-usage")
	if err != nil {
		return nil, err
	}
	var raw []struct {
		Store string `json:"store"`
		// TODO(verify): confirm used/total/avail field names and that they are
		// bytes (not blocks). PBS may name them "used"/"total"/"avail".
		Used  int64 `json:"used"`
		Total int64 `json:"total"`
		Avail int64 `json:"avail"`
		// TODO(verify): confirm PBS provides an estimated-full field and its
		// exact name ("estimated-full-date") and unit (unix seconds). Prefer it
		// over computing our own fill date later.
		EstimatedFull int64 `json:"estimated-full-date"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("pbs: decode datastore usage: %w", err)
	}
	out := make([]DatastoreUsage, len(raw))
	for i, u := range raw {
		out[i] = DatastoreUsage{
			Store:             u.Store,
			UsedBytes:         u.Used,
			TotalBytes:        u.Total,
			AvailBytes:        u.Avail,
			EstimatedFullUnix: u.EstimatedFull,
		}
	}
	return out, nil
}

// Namespaces lists the namespaces of a datastore. The root namespace is the
// empty string and is included in the result.
func (c *Client) Namespaces(ctx context.Context, store string) ([]string, error) {
	data, err := c.get(ctx, "/admin/datastore/"+url.PathEscape(store)+"/namespace")
	if err != nil {
		return nil, err
	}
	var raw []struct {
		// TODO(verify): confirm the namespace field is "ns"; root namespace is
		// represented as the empty string "".
		NS string `json:"ns"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("pbs: decode namespaces: %w", err)
	}
	out := make([]string, len(raw))
	for i, n := range raw {
		out[i] = n.NS // "" is the root namespace, kept as-is
	}
	return out, nil
}

// Groups lists the backup groups in a datastore namespace. Pass "" for the root
// namespace.
func (c *Client) Groups(ctx context.Context, store, namespace string) ([]Group, error) {
	data, err := c.get(ctx, "/admin/datastore/"+url.PathEscape(store)+"/groups"+nsQuery(namespace))
	if err != nil {
		return nil, err
	}
	var raw []struct {
		// TODO(verify): confirm group field names "backup-type"/"backup-id".
		BackupType string `json:"backup-type"`
		BackupID   string `json:"backup-id"`
		// TODO(verify): confirm a last-backup time exists and its name/unit
		// ("last-backup", unix seconds).
		LastBackup int64 `json:"last-backup"`
		// TODO(verify): confirm a per-group snapshot count exists and its name
		// ("backup-count").
		BackupCount int `json:"backup-count"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("pbs: decode groups: %w", err)
	}
	out := make([]Group, len(raw))
	for i, g := range raw {
		out[i] = Group{
			BackupType:     g.BackupType,
			BackupID:       g.BackupID,
			LastBackupUnix: g.LastBackup,
			BackupCount:    g.BackupCount,
		}
	}
	return out, nil
}

// Snapshots lists the snapshots in a datastore namespace. Pass "" for the root
// namespace.
func (c *Client) Snapshots(ctx context.Context, store, namespace string) ([]Snapshot, error) {
	data, err := c.get(ctx, "/admin/datastore/"+url.PathEscape(store)+"/snapshots"+nsQuery(namespace))
	if err != nil {
		return nil, err
	}
	var raw []struct {
		BackupType string `json:"backup-type"`
		BackupID   string `json:"backup-id"`
		// TODO(verify): confirm "backup-time" is unix seconds (not RFC3339).
		BackupTime int64 `json:"backup-time"`
		// TODO(verify): confirm the snapshot size field name ("size", bytes).
		Size int64 `json:"size"`
		// TODO(verify): confirm verify state is a nested object under
		// "verification" with "state"/"upid" (vs a flat "verify-state" field).
		Verification *struct {
			State string `json:"state"`
			UPID  string `json:"upid"`
		} `json:"verification"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("pbs: decode snapshots: %w", err)
	}
	out := make([]Snapshot, len(raw))
	for i, s := range raw {
		snap := Snapshot{
			BackupType: s.BackupType,
			BackupID:   s.BackupID,
			BackupUnix: s.BackupTime,
			SizeBytes:  s.Size,
		}
		if s.Verification != nil {
			snap.Verify = VerifyState{State: s.Verification.State, UPID: s.Verification.UPID}
		}
		out[i] = snap
	}
	return out, nil
}

// FailedBackupTasks lists PBS tasks that are backup tasks AND ended in error.
//
// Filter: a task is included only when its worker type is "backup" and its
// status is not "OK" (PBS reports a successful task's status as "OK"; any other
// non-empty terminal status is a failure). Running tasks (no endtime) are
// excluded.
//
// TODO(verify): with only the baseline DatastoreAudit role the agent may see
// only its own tasks; seeing other users' failed backups may require broader
// permission (e.g. Audit on /system/tasks). Confirm the minimum role and the
// exact query params needed to list failed backup tasks only. See
// docs/pbs-api-notes.md.
func (c *Client) FailedBackupTasks(ctx context.Context) ([]Task, error) {
	// TODO(verify): the node name is almost certainly the PBS hostname, not the
	// literal "localhost" — this path will likely 404 on a real server. Confirm
	// how to discover the node name (e.g. GET /nodes) and build the path from it.
	data, err := c.get(ctx, "/nodes/localhost/tasks")
	if err != nil {
		return nil, err
	}
	var raw []struct {
		UPID string `json:"upid"`
		// TODO(verify): confirm the task-type field name ("worker_type" vs
		// "type"); PBS task lists have used "worker_type".
		WorkerType string `json:"worker_type"`
		Status     string `json:"status"`
		// TODO(verify): confirm "endtime" is unix seconds and absent/0 while
		// the task runs.
		EndTime int64 `json:"endtime"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("pbs: decode tasks: %w", err)
	}
	var out []Task
	for _, t := range raw {
		if t.WorkerType != "backup" {
			continue
		}
		if t.EndTime == 0 {
			continue // still running
		}
		if t.Status == "" || t.Status == "OK" {
			continue // succeeded
		}
		out = append(out, Task{
			UPID:    t.UPID,
			Type:    t.WorkerType,
			Status:  t.Status,
			EndTime: t.EndTime,
		})
	}
	return out, nil
}

// nsQuery returns the ?ns=... query string for a non-root namespace, or "" for
// the root namespace.
//
// TODO(verify): confirm the namespace query parameter name is "ns" in the PBS
// api-viewer.
func nsQuery(namespace string) string {
	if namespace == "" {
		return ""
	}
	return "?ns=" + url.QueryEscape(namespace)
}
