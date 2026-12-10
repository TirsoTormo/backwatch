package web_test

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TirsoTormo/backwatch/server/internal/rules"
	"github.com/TirsoTormo/backwatch/server/internal/store"
	"github.com/TirsoTormo/backwatch/server/internal/web"
)

func openTestStore(t *testing.T) *store.Store {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "test.db")
	st, err := store.Open(context.Background(), dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func seedTestStore(t *testing.T, st *store.Store, now time.Time) {
	t.Helper()
	ctx := context.Background()

	agentID, err := st.AddAgent(ctx, "pve-home", "secret-token-hash-do-not-leak")
	if err != nil {
		t.Fatalf("add agent: %v", err)
	}
	if err := st.TouchAgentReport(ctx, agentID, now.Add(-2*time.Minute)); err != nil {
		t.Fatalf("touch agent report: %v", err)
	}

	// Stale agent (>15m since report)
	staleID, err := st.AddAgent(ctx, "pbs-remote", "another-secret-hash-999")
	if err != nil {
		t.Fatalf("add stale agent: %v", err)
	}
	if err := st.TouchAgentReport(ctx, staleID, now.Add(-25*time.Minute)); err != nil {
		t.Fatalf("touch stale agent report: %v", err)
	}

	// Group 1: OK group with namespace
	okSnap := now.Add(-2*time.Hour - 10*time.Minute).UTC().Format(time.RFC3339)
	gid1, err := st.UpsertGroup(ctx, store.Group{
		AgentID:             agentID,
		Datastore:           "tank-backups",
		Namespace:           "prod",
		BackupType:          "vm",
		BackupID:            "100",
		LastSnapshotAt:      sql.NullString{String: okSnap, Valid: true},
		LastSnapshotSize:    sql.NullInt64{Int64: 1024 * 1024 * 500, Valid: true},
		LastVerifyState:     sql.NullString{String: "ok", Valid: true},
		LastVerifyAt:        sql.NullString{String: now.Add(-24 * time.Hour).UTC().Format(time.RFC3339), Valid: true},
		RecentIntervalsJSON: sql.NullString{String: "[86400,86400,86400]", Valid: true},
		SnapshotCount:       sql.NullInt64{Int64: 10, Valid: true},
	})
	if err != nil {
		t.Fatalf("upsert group 1: %v", err)
	}
	if err := st.SetGroupState(ctx, gid1, "ok", now.Add(-24*time.Hour)); err != nil {
		t.Fatalf("set group 1 state: %v", err)
	}

	// Group 2: Failed group without namespace
	failSnap := now.Add(-50 * time.Hour).UTC().Format(time.RFC3339)
	gid2, err := st.UpsertGroup(ctx, store.Group{
		AgentID:             agentID,
		Datastore:           "tank-backups",
		Namespace:           "",
		BackupType:          "ct",
		BackupID:            "205",
		LastSnapshotAt:      sql.NullString{String: failSnap, Valid: true},
		LastSnapshotSize:    sql.NullInt64{Int64: 1024 * 1024 * 100, Valid: true},
		RecentIntervalsJSON: sql.NullString{String: "[86400,86400,86400]", Valid: true},
		SnapshotCount:       sql.NullInt64{Int64: 5, Valid: true},
	})
	if err != nil {
		t.Fatalf("upsert group 2: %v", err)
	}
	if err := st.SetGroupState(ctx, gid2, "failed", now.Add(-2*time.Hour)); err != nil {
		t.Fatalf("set group 2 state: %v", err)
	}

	// Group 3: NULL state (treated as learning) and no snapshot yet
	if _, err := st.UpsertGroup(ctx, store.Group{
		AgentID:       agentID,
		Datastore:     "tank-backups",
		BackupType:    "host",
		BackupID:      "nas01",
		SnapshotCount: sql.NullInt64{Int64: 1, Valid: true},
	}); err != nil {
		t.Fatalf("upsert group 3: %v", err)
	}

	// Datastore with usage and estimated full
	if err := st.UpsertDatastore(ctx, store.Datastore{
		AgentID:         agentID,
		Name:            "tank-backups",
		UsedBytes:       sql.NullInt64{Int64: 950 * 1024 * 1024 * 1024, Valid: true},
		TotalBytes:      sql.NullInt64{Int64: 1000 * 1024 * 1024 * 1024, Valid: true},
		EstimatedFullAt: sql.NullString{String: now.Add(5 * 24 * time.Hour).UTC().Format(time.RFC3339), Valid: true},
	}); err != nil {
		t.Fatalf("upsert datastore: %v", err)
	}

	// Failed task
	if err := st.RecordFailedTask(ctx, store.FailedTask{
		AgentID: agentID,
		UPID:    "UPID:pbs:00001234:000ABCDE:67580000:backup:tank\\x3avm\\x2f100:root@pam:",
		Type:    sql.NullString{String: "backup", Valid: true},
		Status:  sql.NullString{String: "backup failed: timeout", Valid: true},
		EndTime: sql.NullString{String: now.Add(-1 * time.Hour).UTC().Format(time.RFC3339), Valid: true},
	}); err != nil {
		t.Fatalf("record failed task: %v", err)
	}
}

func TestDashboardAcceptance(t *testing.T) {
	st := openTestStore(t)
	now := time.Now().UTC()
	seedTestStore(t, st, now)

	eng := rules.New(st)
	h := web.Handler(st, eng, "secret")

	t.Run("1_no_authorization_header", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusUnauthorized)
		}
		gotAuth := rec.Header().Get("WWW-Authenticate")
		wantAuth := `Basic realm="backwatch"`
		if gotAuth != wantAuth {
			t.Fatalf("WWW-Authenticate = %q, want %q", gotAuth, wantAuth)
		}
	})

	t.Run("2_wrong_password_and_wrong_user", func(t *testing.T) {
		cases := []struct {
			name string
			user string
			pass string
		}{
			{"wrong_password", "admin", "wrong"},
			{"wrong_user", "root", "secret"},
			{"empty_creds", "", ""},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				req := httptest.NewRequest(http.MethodGet, "/", nil)
				req.SetBasicAuth(tc.user, tc.pass)
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, req)

				if rec.Code != http.StatusUnauthorized {
					t.Fatalf("status = %d, want %d", rec.Code, http.StatusUnauthorized)
				}
				if got := rec.Header().Get("WWW-Authenticate"); got != `Basic realm="backwatch"` {
					t.Fatalf("WWW-Authenticate = %q, want Basic realm=\"backwatch\"", got)
				}
			})
		}
	})

	t.Run("3_overview_with_valid_creds", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.SetBasicAuth("admin", "secret")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body.String())
		}
		ct := rec.Header().Get("Content-Type")
		if !strings.Contains(ct, "text/html") {
			t.Fatalf("Content-Type = %q, want text/html", ct)
		}
		body := rec.Body.String()

		for _, want := range []string{
			"tank-backups [prod] vm/100",
			"tank-backups ct/205",
			"tank-backups host/nas01",
			"failed",
			"2h10m",
			"95%",
			"UPID:pbs:00001234",
			"backup failed: timeout",
			"pve-home",
			"pbs-remote",
			"stale",
			"/static/htmx.min.js",
			"/static/favicon.svg",
			"/static/backwatch-symbol.svg",
			`hx-get="/partials/groups"`,
			`hx-trigger="every 30s"`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("overview body missing %q", want)
			}
		}

		// Security: token hashes and password must never appear in HTML.
		for _, forbidden := range []string{
			"secret-token-hash-do-not-leak",
			"another-secret-hash-999",
		} {
			if strings.Contains(body, forbidden) {
				t.Errorf("overview body leaked secret %q", forbidden)
			}
		}
	})

	t.Run("4_partials_groups_fragment", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/partials/groups", nil)
		req.SetBasicAuth("admin", "secret")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
		}
		body := rec.Body.String()
		if strings.Contains(strings.ToLower(body), "<html") {
			t.Fatalf("fragment response unexpectedly contains <html")
		}
		if strings.Contains(strings.ToLower(body), "<head") {
			t.Fatalf("fragment response unexpectedly contains <head")
		}
		if !strings.Contains(body, "tank-backups [prod] vm/100") {
			t.Fatalf("fragment response missing seeded group")
		}
		if !strings.Contains(body, "failed") {
			t.Fatalf("fragment response missing failed state")
		}
	})

	t.Run("5_static_htmx_asset", func(t *testing.T) {
		for _, path := range []string{
			"/static/htmx.min.js",
			"/static/favicon.svg",
			"/static/backwatch-symbol.svg",
			"/static/style.css",
		} {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			req.SetBasicAuth("admin", "secret")
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("GET %s status = %d, want %d", path, rec.Code, http.StatusOK)
			}
			if rec.Body.Len() == 0 {
				t.Fatalf("GET %s returned empty body", path)
			}
		}
	})

	t.Run("6_empty_admin_password_always_500", func(t *testing.T) {
		unconfigured := web.Handler(st, eng, "")
		for _, tc := range []struct {
			method string
			path   string
			auth   bool
		}{
			{http.MethodGet, "/", false},
			{http.MethodGet, "/", true},
			{http.MethodGet, "/partials/groups", true},
			{http.MethodGet, "/static/htmx.min.js", false},
			{http.MethodPost, "/", true},
		} {
			req := httptest.NewRequest(tc.method, tc.path, nil)
			if tc.auth {
				req.SetBasicAuth("admin", "")
			}
			rec := httptest.NewRecorder()
			unconfigured.ServeHTTP(rec, req)

			if rec.Code != http.StatusInternalServerError {
				t.Fatalf("%s %s (auth=%v) status = %d, want 500", tc.method, tc.path, tc.auth, rec.Code)
			}
			body := rec.Body.String()
			if strings.Contains(body, "tank-backups") {
				t.Fatalf("%s %s leaked group data when password empty", tc.method, tc.path)
			}
			if !strings.Contains(body, "dashboard password not configured") {
				t.Fatalf("%s %s body = %q, want mention of dashboard password not configured", tc.method, tc.path, body)
			}
		}
	})

	t.Run("7_post_to_root_returns_405", func(t *testing.T) {
		for _, path := range []string{"/", "/partials/groups", "/static/htmx.min.js"} {
			req := httptest.NewRequest(http.MethodPost, path, nil)
			req.SetBasicAuth("admin", "secret")
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if rec.Code != http.StatusMethodNotAllowed {
				t.Fatalf("POST %s status = %d, want %d", path, rec.Code, http.StatusMethodNotAllowed)
			}
		}
	})

	t.Run("8_unknown_route_returns_404", func(t *testing.T) {
		for _, path := range []string{"/nope", "/static/nonexistent.js"} {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			req.SetBasicAuth("admin", "secret")
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if rec.Code != http.StatusNotFound {
				t.Fatalf("GET %s status = %d, want %d", path, rec.Code, http.StatusNotFound)
			}
		}
	})
}

func TestHTMLEscapingPreventsXSS(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()
	agentID, err := st.AddAgent(ctx, `<script>alert("xss-agent")</script>`, "hash123")
	if err != nil {
		t.Fatalf("add agent: %v", err)
	}
	if _, err := st.UpsertGroup(ctx, store.Group{
		AgentID:    agentID,
		Datastore:  `<img src=x onerror=alert(1)>`,
		Namespace:  `ns"><script>`,
		BackupType: "vm",
		BackupID:   "101",
	}); err != nil {
		t.Fatalf("upsert group: %v", err)
	}

	h := web.Handler(st, rules.New(st), "secret")
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.SetBasicAuth("admin", "secret")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if strings.Contains(body, `<script>alert("xss-agent")</script>`) {
		t.Fatalf("raw <script> tag from agent name was not escaped")
	}
	if strings.Contains(body, `<img src=x onerror=alert(1)>`) {
		t.Fatalf("raw <img> tag from datastore was not escaped")
	}
}

func TestEmptyStoreRendersCleanly(t *testing.T) {
	st := openTestStore(t)
	h := web.Handler(st, rules.New(st), "secret")

	for _, path := range []string{"/", "/partials/groups"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.SetBasicAuth("admin", "secret")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", path, rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "No backup groups reported yet.") {
			t.Fatalf("GET %s missing empty groups message", path)
		}
	}
}

func TestMultiAgentConditionsAndAgentStaleness(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()

	// Agent 1: fresh report (5m ago), has a late group.
	a1, err := st.AddAgent(ctx, "fresh-agent", "tok-1")
	if err != nil {
		t.Fatalf("add agent 1: %v", err)
	}
	if err := st.TouchAgentReport(ctx, a1, now.Add(-5*time.Minute)); err != nil {
		t.Fatalf("touch agent 1: %v", err)
	}
	g1, err := st.UpsertGroup(ctx, store.Group{
		AgentID:             a1,
		Datastore:           "ds1",
		BackupType:          "vm",
		BackupID:            "10",
		LastSnapshotAt:      sql.NullString{String: now.Add(-32 * time.Hour).UTC().Format(time.RFC3339), Valid: true},
		RecentIntervalsJSON: sql.NullString{String: "[86400,86400,86400]", Valid: true},
		SnapshotCount:       sql.NullInt64{Int64: 4, Valid: true},
	})
	if err != nil {
		t.Fatalf("upsert group 1: %v", err)
	}
	if err := st.SetGroupState(ctx, g1, "late", now.Add(-2*time.Hour)); err != nil {
		t.Fatalf("set group 1 state: %v", err)
	}

	// Agent 2: missing LastReportAt (stale), has a full datastore without estimate.
	a2, err := st.AddAgent(ctx, "never-seen-agent", "tok-2")
	if err != nil {
		t.Fatalf("add agent 2: %v", err)
	}
	if err := st.UpsertDatastore(ctx, store.Datastore{
		AgentID:    a2,
		Name:       "ds2-full",
		UsedBytes:  sql.NullInt64{Int64: 95, Valid: true},
		TotalBytes: sql.NullInt64{Int64: 100, Valid: true},
	}); err != nil {
		t.Fatalf("upsert ds2: %v", err)
	}
	// Datastore with missing usage fields should render without panicking.
	if err := st.UpsertDatastore(ctx, store.Datastore{
		AgentID: a2,
		Name:    "ds2-unknown",
	}); err != nil {
		t.Fatalf("upsert ds2-unknown: %v", err)
	}

	h := web.Handler(st, rules.New(st), "secret")
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.SetBasicAuth("admin", "secret")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()

	for _, want := range []string{
		"fresh-agent",
		"never-seen-agent",
		"badge-active",
		"badge-stale",
		"ds1 vm/10 backup is late",
		"datastore ds2-full is 95% used",
		"disk_full",
		"ds2-unknown",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("body missing %q", want)
		}
	}
}
