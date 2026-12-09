package collect

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/TirsoTormo/backwatch/agent/internal/pbs"
	"github.com/TirsoTormo/backwatch/shared/report"
)

// fakeReader is a hand-written PBSReader driven by table data. Any non-nil err
// field makes the matching method fail, exercising the unreachable path.
type fakeReader struct {
	datastores []pbs.Datastore
	usage      []pbs.DatastoreUsage
	namespaces map[string][]string       // store -> namespaces
	groups     map[string][]pbs.Group    // store|ns -> groups
	snapshots  map[string][]pbs.Snapshot // store|ns -> snapshots
	tasks      []pbs.Task

	errDatastores error
	errUsage      error
	errNamespaces error
	errGroups     error
	errSnapshots  error
	errTasks      error
}

func key(store, ns string) string { return store + "|" + ns }

func (f *fakeReader) Datastores(context.Context) ([]pbs.Datastore, error) {
	return f.datastores, f.errDatastores
}
func (f *fakeReader) DatastoreUsage(context.Context) ([]pbs.DatastoreUsage, error) {
	return f.usage, f.errUsage
}
func (f *fakeReader) Namespaces(_ context.Context, store string) ([]string, error) {
	return f.namespaces[store], f.errNamespaces
}
func (f *fakeReader) Groups(_ context.Context, store, ns string) ([]pbs.Group, error) {
	return f.groups[key(store, ns)], f.errGroups
}
func (f *fakeReader) Snapshots(_ context.Context, store, ns string) ([]pbs.Snapshot, error) {
	return f.snapshots[key(store, ns)], f.errSnapshots
}
func (f *fakeReader) FailedBackupTasks(context.Context) ([]pbs.Task, error) {
	return f.tasks, f.errTasks
}

// twoNamespaceReader mirrors fakepbs: store "backups" with root + "prod".
func twoNamespaceReader() *fakeReader {
	return &fakeReader{
		datastores: []pbs.Datastore{{Name: "backups"}},
		usage: []pbs.DatastoreUsage{{
			Store: "backups", UsedBytes: 500 << 30, TotalBytes: 1000 << 30,
			EstimatedFullUnix: 1800000000,
		}},
		namespaces: map[string][]string{"backups": {"", "prod"}},
		groups: map[string][]pbs.Group{
			key("backups", ""): {
				{BackupType: "vm", BackupID: "100"},
				{BackupType: "ct", BackupID: "200"},
			},
			key("backups", "prod"): {
				{BackupType: "vm", BackupID: "900"},
			},
		},
		snapshots: map[string][]pbs.Snapshot{
			key("backups", ""): {
				{BackupType: "vm", BackupID: "100", BackupUnix: 1733600000, SizeBytes: 10 << 30, Verify: pbs.VerifyState{State: "ok"}},
				{BackupType: "vm", BackupID: "100", BackupUnix: 1733586000, SizeBytes: 9 << 30},
				{BackupType: "ct", BackupID: "200", BackupUnix: 1733500000, SizeBytes: 2 << 30, Verify: pbs.VerifyState{State: "failed"}},
			},
			key("backups", "prod"): {
				{BackupType: "vm", BackupID: "900", BackupUnix: 1733610000, SizeBytes: 40 << 30, Verify: pbs.VerifyState{State: "ok"}},
				{BackupType: "vm", BackupID: "900", BackupUnix: 1733596800, SizeBytes: 39 << 30},
			},
		},
		tasks: []pbs.Task{
			{UPID: "UPID:x:fail", Type: "backup", Status: "connection reset", EndTime: 1733700000},
		},
	}
}

var testNow = time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)

func TestBuild_TwoNamespaces(t *testing.T) {
	r := twoNamespaceReader()
	rep := Build(context.Background(), r, Options{AgentID: "agent-1", Node: "pbs01"}, testNow)

	if rep.ReportVersion != report.Version {
		t.Errorf("ReportVersion = %d, want %d", rep.ReportVersion, report.Version)
	}
	if _, err := time.Parse(time.RFC3339, rep.SentAt); err != nil {
		t.Errorf("SentAt %q not RFC3339: %v", rep.SentAt, err)
	}
	if rep.AgentID != "agent-1" {
		t.Errorf("AgentID = %q, want agent-1", rep.AgentID)
	}
	if !rep.PBS.Reachable || rep.PBS.Node != "pbs01" || rep.PBS.Error != "" {
		t.Errorf("PBS = %+v, want reachable node=pbs01 no error", rep.PBS)
	}

	// Three groups: vm/100 and ct/200 in root, vm/900 in prod.
	if len(rep.Groups) != 3 {
		t.Fatalf("got %d groups, want 3: %+v", len(rep.Groups), rep.Groups)
	}

	byID := map[string]report.Group{}
	for _, g := range rep.Groups {
		byID[g.BackupID] = g
	}

	// vm/100: newest is 1733600000, size 10 GiB, verify ok, 1 interval.
	g100 := byID["100"]
	if g100.SnapshotCount != 2 {
		t.Errorf("vm/100 SnapshotCount = %d, want 2", g100.SnapshotCount)
	}
	wantNewest := time.Unix(1733600000, 0).UTC().Format(time.RFC3339)
	if g100.LastSnapshotAt != wantNewest {
		t.Errorf("vm/100 LastSnapshotAt = %q, want %q", g100.LastSnapshotAt, wantNewest)
	}
	if g100.LastSnapshotSizeBytes != 10<<30 {
		t.Errorf("vm/100 size = %d, want %d", g100.LastSnapshotSizeBytes, int64(10)<<30)
	}
	if g100.LastVerifyState != "ok" {
		t.Errorf("vm/100 verify = %q, want ok", g100.LastVerifyState)
	}
	if len(g100.RecentIntervalsSec) == 0 {
		t.Errorf("vm/100 expected non-empty intervals (2 snapshots)")
	}
	if g100.Namespace != "" {
		t.Errorf("vm/100 namespace = %q, want root empty", g100.Namespace)
	}

	// ct/200 has a single snapshot -> no intervals.
	if byID["200"].SnapshotCount != 1 {
		t.Errorf("ct/200 SnapshotCount = %d, want 1", byID["200"].SnapshotCount)
	}
	if len(byID["200"].RecentIntervalsSec) != 0 {
		t.Errorf("ct/200 expected no intervals (1 snapshot), got %v", byID["200"].RecentIntervalsSec)
	}
	if byID["200"].LastVerifyState != "failed" {
		t.Errorf("ct/200 verify = %q, want failed", byID["200"].LastVerifyState)
	}

	// vm/900 lives in prod with 2 snapshots.
	g900 := byID["900"]
	if g900.Namespace != "prod" {
		t.Errorf("vm/900 namespace = %q, want prod", g900.Namespace)
	}
	if len(g900.RecentIntervalsSec) == 0 {
		t.Errorf("vm/900 expected non-empty intervals (2 snapshots)")
	}

	// Datastore mapped, estimated-full from PBS value.
	if len(rep.Datastores) != 1 {
		t.Fatalf("got %d datastores, want 1", len(rep.Datastores))
	}
	ds := rep.Datastores[0]
	if ds.Name != "backups" || ds.UsedBytes != 500<<30 || ds.TotalBytes != 1000<<30 {
		t.Errorf("datastore = %+v", ds)
	}
	if ds.EstimatedFullAt == "" {
		t.Errorf("expected EstimatedFullAt set from PBS value")
	}

	if len(rep.FailedTasks) != 1 || rep.FailedTasks[0].UPID != "UPID:x:fail" {
		t.Errorf("failed tasks = %+v", rep.FailedTasks)
	}
	if rep.DeletedSnapshotsSinceLast != 0 {
		t.Errorf("DeletedSnapshotsSinceLast = %d, want 0", rep.DeletedSnapshotsSinceLast)
	}
}

func TestBuild_NoEstimatedFull(t *testing.T) {
	r := twoNamespaceReader()
	r.usage[0].EstimatedFullUnix = 0
	rep := Build(context.Background(), r, Options{Node: "n"}, testNow)
	if rep.Datastores[0].EstimatedFullAt != "" {
		t.Errorf("EstimatedFullAt = %q, want empty when PBS gives none", rep.Datastores[0].EstimatedFullAt)
	}
}

func TestBuild_FirstReadErrors(t *testing.T) {
	r := &fakeReader{errDatastores: errors.New("token revoked (401)")}
	rep := Build(context.Background(), r, Options{Node: "pbs01"}, testNow)

	if rep.PBS.Reachable {
		t.Errorf("expected Reachable=false")
	}
	if rep.PBS.Node != "pbs01" {
		t.Errorf("Node = %q, want pbs01", rep.PBS.Node)
	}
	if rep.PBS.Error == "" {
		t.Errorf("expected non-empty Error")
	}
	if len(rep.Datastores) != 0 || len(rep.Groups) != 0 || len(rep.FailedTasks) != 0 {
		t.Errorf("expected empty datasets on unreachable path")
	}
	if rep.ReportVersion != report.Version {
		t.Errorf("ReportVersion = %d, want %d", rep.ReportVersion, report.Version)
	}
	if _, err := time.Parse(time.RFC3339, rep.SentAt); err != nil {
		t.Errorf("SentAt %q not RFC3339", rep.SentAt)
	}
}

func TestBuild_LaterReadErrors(t *testing.T) {
	// A read deep in the walk fails: still unreachable, no partial data.
	r := twoNamespaceReader()
	r.errSnapshots = errors.New("read timeout")
	rep := Build(context.Background(), r, Options{Node: "n"}, testNow)
	if rep.PBS.Reachable {
		t.Errorf("expected Reachable=false when snapshots read fails")
	}
	if len(rep.Groups) != 0 || len(rep.Datastores) != 0 {
		t.Errorf("expected no partial data, got %d groups %d datastores", len(rep.Groups), len(rep.Datastores))
	}
}

func TestBuild_AnonymizeHidesNamesDeterministically(t *testing.T) {
	r := twoNamespaceReader()
	a := Build(context.Background(), r, Options{Anonymize: true}, testNow)
	b := Build(context.Background(), r, Options{Anonymize: true}, testNow)

	if !reflect.DeepEqual(a.Groups, b.Groups) || !reflect.DeepEqual(a.Datastores, b.Datastores) {
		t.Errorf("anonymized output not deterministic across two Build calls")
	}

	for _, g := range a.Groups {
		if g.BackupID == "100" || g.BackupID == "200" || g.BackupID == "900" {
			t.Errorf("raw backup id leaked: %q", g.BackupID)
		}
		if g.Datastore == "backups" {
			t.Errorf("raw datastore leaked in group: %q", g.Datastore)
		}
		// prod namespace must be hashed; root stays "".
		if g.Namespace == "prod" {
			t.Errorf("raw namespace leaked: %q", g.Namespace)
		}
		// BackupType is deliberately not anonymized.
		if g.BackupType != "vm" && g.BackupType != "ct" {
			t.Errorf("backup type changed under anonymize: %q", g.BackupType)
		}
	}
	for _, d := range a.Datastores {
		if d.Name == "backups" {
			t.Errorf("raw datastore name leaked: %q", d.Name)
		}
	}

	// A hashed value is a 12-char hex prefix.
	for _, g := range a.Groups {
		if len(g.BackupID) != 12 {
			t.Errorf("anon backup id %q not 12 hex chars", g.BackupID)
		}
	}
}

func TestBuild_NoAnonymizeKeepsNames(t *testing.T) {
	r := twoNamespaceReader()
	rep := Build(context.Background(), r, Options{Anonymize: false}, testNow)

	var sawRaw100, sawProd, sawStore bool
	for _, g := range rep.Groups {
		if g.BackupID == "100" {
			sawRaw100 = true
		}
		if g.Namespace == "prod" {
			sawProd = true
		}
		if g.Datastore == "backups" {
			sawStore = true
		}
	}
	if !sawRaw100 || !sawProd || !sawStore {
		t.Errorf("expected raw names kept when Anonymize=false: raw100=%v prod=%v store=%v", sawRaw100, sawProd, sawStore)
	}
}

func TestBuild_ErrorCarriesNoSecret(t *testing.T) {
	// Defense in depth: the error string must not look like it embeds a token.
	r := &fakeReader{errDatastores: errors.New("pbs: GET /admin/datastore: unexpected status 401")}
	rep := Build(context.Background(), r, Options{}, testNow)
	if strings.Contains(rep.PBS.Error, "PBSAPIToken") {
		t.Errorf("error leaked token material: %q", rep.PBS.Error)
	}
}
