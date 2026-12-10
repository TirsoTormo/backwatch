package report

import (
	"encoding/json"
	"testing"
)

// TestGoldenJSON pins the exact v1 wire format the server will depend on. It
// marshals a fully-populated Report (PBS reachable, one datastore, one group
// including SnapshotCount, one failed task) and asserts the exact JSON string.
//
// If any field name, tag, or omitempty behaviour changes, this test fails. That
// is the point: the server parses this contract, so a silent rename must break
// here rather than in production.
func TestGoldenJSON(t *testing.T) {
	rep := Report{
		ReportVersion: Version,
		AgentID:       "agent-1",
		SentAt:        "2026-12-09T10:00:00Z",
		PBS: PBSStatus{
			Node:      "pbs01",
			Reachable: true,
		},
		Datastores: []Datastore{
			{
				Name:            "backups",
				UsedBytes:       536870912000,
				TotalBytes:      1073741824000,
				EstimatedFullAt: "2027-01-15T00:00:00Z",
			},
		},
		Groups: []Group{
			{
				Datastore:             "backups",
				Namespace:             "prod",
				BackupType:            "vm",
				BackupID:              "100",
				SnapshotCount:         7,
				LastSnapshotAt:        "2026-12-09T09:00:00Z",
				LastSnapshotSizeBytes: 10737418240,
				RecentIntervalsSec:    []int64{86400, 86400},
				LastVerifyState:       "ok",
				LastVerifyAt:          "2026-12-09T09:05:00Z",
			},
		},
		FailedTasks: []FailedTask{
			{
				UPID:    "UPID:pbs01:0000ABCD:backup:vm-100:",
				Type:    "backup",
				Status:  "connection reset by peer",
				EndTime: "2026-12-09T08:30:00Z",
			},
		},
		DeletedSnapshotsSinceLast: 3,
	}

	got, err := json.Marshal(rep)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	const want = `{"report_version":1,"agent_id":"agent-1","sent_at":"2026-12-09T10:00:00Z","pbs":{"node":"pbs01","reachable":true},"datastores":[{"name":"backups","used_bytes":536870912000,"total_bytes":1073741824000,"estimated_full_at":"2027-01-15T00:00:00Z"}],"groups":[{"datastore":"backups","namespace":"prod","backup_type":"vm","backup_id":"100","snapshot_count":7,"last_snapshot_at":"2026-12-09T09:00:00Z","last_snapshot_size_bytes":10737418240,"recent_intervals_sec":[86400,86400],"last_verify_state":"ok","last_verify_at":"2026-12-09T09:05:00Z"}],"failed_tasks":[{"upid":"UPID:pbs01:0000ABCD:backup:vm-100:","type":"backup","status":"connection reset by peer","endtime":"2026-12-09T08:30:00Z"}],"deleted_snapshots_since_last":3}`

	if string(got) != want {
		t.Errorf("golden JSON mismatch\n got: %s\nwant: %s", got, want)
	}
}

// TestSnapshotCountZeroIsEmitted guards that a zero SnapshotCount still appears
// on the wire. The field has no omitempty on purpose: a group dropping to zero
// snapshots is exactly the mass-deletion signal the server looks for, so it must
// never be silently omitted.
func TestSnapshotCountZeroIsEmitted(t *testing.T) {
	g := Group{Datastore: "backups", Namespace: "", BackupType: "vm", BackupID: "100"}
	got, err := json.Marshal(g)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	const want = `{"datastore":"backups","namespace":"","backup_type":"vm","backup_id":"100","snapshot_count":0}`
	if string(got) != want {
		t.Errorf("zero snapshot_count not emitted\n got: %s\nwant: %s", got, want)
	}
}
