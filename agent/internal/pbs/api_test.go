package pbs

import (
	"context"
	"testing"

	"github.com/TirsoTormo/backwatch/agent/internal/pbs/fakepbs"
)

// newTestClient starts a fakepbs and returns a client pinned to it.
func newTestClient(t *testing.T) (*Client, func()) {
	t.Helper()
	srv := fakepbs.New()
	c, err := NewClient(srv.URL(), "user@pbs!tok", "s3cr3t", srv.Fingerprint())
	if err != nil {
		srv.Close()
		t.Fatalf("NewClient: %v", err)
	}
	return c, srv.Close
}

func TestDatastores(t *testing.T) {
	c, done := newTestClient(t)
	defer done()

	ds, err := c.Datastores(context.Background())
	if err != nil {
		t.Fatalf("Datastores: %v", err)
	}
	if len(ds) != 1 || ds[0].Name != "backups" {
		t.Fatalf("got %+v", ds)
	}
}

func TestDatastoreUsage(t *testing.T) {
	c, done := newTestClient(t)
	defer done()

	us, err := c.DatastoreUsage(context.Background())
	if err != nil {
		t.Fatalf("DatastoreUsage: %v", err)
	}
	if len(us) != 1 {
		t.Fatalf("want 1 usage row, got %d", len(us))
	}
	u := us[0]
	if u.Store != "backups" {
		t.Fatalf("store = %q", u.Store)
	}
	if u.UsedBytes != int64(500)<<30 || u.TotalBytes != int64(1000)<<30 {
		t.Fatalf("bytes wrong: used=%d total=%d", u.UsedBytes, u.TotalBytes)
	}
	if u.EstimatedFullUnix != 1800000000 {
		t.Fatalf("estimated-full = %d, want 1800000000", u.EstimatedFullUnix)
	}
}

func TestNamespaces(t *testing.T) {
	c, done := newTestClient(t)
	defer done()

	ns, err := c.Namespaces(context.Background(), "backups")
	if err != nil {
		t.Fatalf("Namespaces: %v", err)
	}
	if len(ns) != 2 {
		t.Fatalf("want 2 namespaces, got %d: %+v", len(ns), ns)
	}
	// Root namespace must be representable as "".
	var sawRoot, sawProd bool
	for _, n := range ns {
		switch n {
		case "":
			sawRoot = true
		case "prod":
			sawProd = true
		}
	}
	if !sawRoot {
		t.Fatalf("root namespace (empty string) not present: %+v", ns)
	}
	if !sawProd {
		t.Fatalf("prod namespace not present: %+v", ns)
	}
}

func TestGroupsBothNamespaces(t *testing.T) {
	c, done := newTestClient(t)
	defer done()
	ctx := context.Background()

	root, err := c.Groups(ctx, "backups", "")
	if err != nil {
		t.Fatalf("Groups root: %v", err)
	}
	if len(root) != 2 {
		t.Fatalf("root groups = %d, want 2", len(root))
	}
	if root[0].BackupType != "vm" || root[0].BackupID != "100" {
		t.Fatalf("root group[0] = %+v", root[0])
	}
	if root[0].LastBackupUnix == 0 || root[0].BackupCount == 0 {
		t.Fatalf("root group[0] missing last-backup/count: %+v", root[0])
	}

	prod, err := c.Groups(ctx, "backups", "prod")
	if err != nil {
		t.Fatalf("Groups prod: %v", err)
	}
	if len(prod) != 1 || prod[0].BackupID != "900" {
		t.Fatalf("prod groups = %+v", prod)
	}
}

func TestSnapshotsBothNamespaces(t *testing.T) {
	c, done := newTestClient(t)
	defer done()
	ctx := context.Background()

	root, err := c.Snapshots(ctx, "backups", "")
	if err != nil {
		t.Fatalf("Snapshots root: %v", err)
	}
	if len(root) != 3 {
		t.Fatalf("root snapshots = %d, want 3", len(root))
	}
	// First snapshot carries an "ok" verify state.
	if root[0].Verify.State != "ok" {
		t.Fatalf("root snap[0] verify = %q, want ok", root[0].Verify.State)
	}
	// Second snapshot has no verification object -> empty state.
	if root[1].Verify.State != "" {
		t.Fatalf("root snap[1] verify = %q, want empty", root[1].Verify.State)
	}
	if root[0].BackupUnix == 0 || root[0].SizeBytes == 0 {
		t.Fatalf("root snap[0] missing time/size: %+v", root[0])
	}

	prod, err := c.Snapshots(ctx, "backups", "prod")
	if err != nil {
		t.Fatalf("Snapshots prod: %v", err)
	}
	if len(prod) != 2 {
		t.Fatalf("prod snapshots = %d, want 2", len(prod))
	}
	if prod[0].BackupID != "900" {
		t.Fatalf("prod snap[0] = %+v", prod[0])
	}
}

func TestFailedBackupTasks(t *testing.T) {
	c, done := newTestClient(t)
	defer done()

	tasks, err := c.FailedBackupTasks(context.Background())
	if err != nil {
		t.Fatalf("FailedBackupTasks: %v", err)
	}
	// Only the one failed BACKUP task; the OK backup and the failed GC task
	// must be excluded.
	if len(tasks) != 1 {
		t.Fatalf("want 1 failed backup task, got %d: %+v", len(tasks), tasks)
	}
	got := tasks[0]
	if got.Type != "backup" {
		t.Fatalf("type = %q, want backup", got.Type)
	}
	if got.UPID != "UPID:localhost:0000A1:backup-fail" {
		t.Fatalf("upid = %q", got.UPID)
	}
	if got.Status == "OK" || got.Status == "" {
		t.Fatalf("status should be a failure, got %q", got.Status)
	}
	if got.EndTime == 0 {
		t.Fatalf("endtime should be set")
	}
}

// TestFakePBSFingerprintUsable guards that the fingerprint the fake exposes is
// actually the one a client can pin (parses to 32 bytes).
func TestFakePBSFingerprintUsable(t *testing.T) {
	srv := fakepbs.New()
	defer srv.Close()
	if _, err := normalizeFingerprint(srv.Fingerprint()); err != nil {
		t.Fatalf("fake fingerprint not usable: %v", err)
	}
}
