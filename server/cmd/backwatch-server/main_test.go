package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TirsoTormo/backwatch/server/internal/ingest"
	"github.com/TirsoTormo/backwatch/server/internal/rules"
	"github.com/TirsoTormo/backwatch/server/internal/store"
	"github.com/TirsoTormo/backwatch/shared/report"
)

func TestEndToEnd_IngestRulesDashboard(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "backwatch.db")
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()

	eng := rules.New(st)

	token, err := ingest.GenerateToken()
	if err != nil {
		t.Fatalf("ingest.GenerateToken: %v", err)
	}
	if _, err := st.AddAgent(ctx, "lab", ingest.HashToken(token)); err != nil {
		t.Fatalf("store.AddAgent: %v", err)
	}

	srv := httptest.NewServer(newMux(st, eng, "secret"))
	defer srv.Close()

	t.Run("ingest flows through rules to authenticated dashboard", func(t *testing.T) {
		now := time.Now().UTC()
		rep := report.Report{
			ReportVersion: report.Version,
			AgentID:       "lab",
			SentAt:        now.Format(time.RFC3339),
			PBS: report.PBSStatus{
				Node:      "pbs-lab",
				Reachable: true,
			},
			Datastores: []report.Datastore{
				{
					Name:       "pbs-main",
					UsedBytes:  1024 * 1024 * 1024,
					TotalBytes: 10 * 1024 * 1024 * 1024,
				},
			},
			Groups: []report.Group{
				{
					Datastore:             "pbs-main",
					Namespace:             "",
					BackupType:            "vm",
					BackupID:              "101",
					SnapshotCount:         5,
					LastSnapshotAt:        now.Add(-10 * time.Minute).Format(time.RFC3339),
					LastSnapshotSizeBytes: 512 * 1024 * 1024,
					RecentIntervalsSec:    []int64{3600, 3600, 3600, 3600},
					LastVerifyState:       "ok",
					LastVerifyAt:          now.Add(-1 * time.Hour).Format(time.RFC3339),
				},
			},
		}

		payload, err := json.Marshal(rep)
		if err != nil {
			t.Fatalf("json.Marshal: %v", err)
		}

		req, err := http.NewRequest(http.MethodPost, srv.URL+"/api/v1/reports", bytes.NewReader(payload))
		if err != nil {
			t.Fatalf("http.NewRequest POST: %v", err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")

		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatalf("POST /api/v1/reports: %v", err)
		}
		resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			t.Fatalf("POST /api/v1/reports status = %d, want 2xx", resp.StatusCode)
		}

		dashReq, err := http.NewRequest(http.MethodGet, srv.URL+"/", nil)
		if err != nil {
			t.Fatalf("http.NewRequest GET: %v", err)
		}
		dashReq.SetBasicAuth("admin", "secret")

		dashResp, err := srv.Client().Do(dashReq)
		if err != nil {
			t.Fatalf("GET /: %v", err)
		}
		defer dashResp.Body.Close()

		if dashResp.StatusCode != http.StatusOK {
			t.Fatalf("GET / status = %d, want 200", dashResp.StatusCode)
		}

		bodyBytes, err := io.ReadAll(dashResp.Body)
		if err != nil {
			t.Fatalf("io.ReadAll: %v", err)
		}
		body := string(bodyBytes)

		if !strings.Contains(body, "pbs-main vm/101") {
			t.Errorf("dashboard body does not contain group label %q; body:\n%s", "pbs-main vm/101", body)
		}
		if !strings.Contains(body, "badge-ok") {
			t.Errorf("dashboard body does not show rule-evaluated state %q", "badge-ok")
		}
	})

	t.Run("dashboard rejects unauthenticated request", func(t *testing.T) {
		resp, err := srv.Client().Get(srv.URL + "/")
		if err != nil {
			t.Fatalf("GET /: %v", err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("GET / without auth status = %d, want 401", resp.StatusCode)
		}
	})
}

func TestVersionOutput(t *testing.T) {
	var buf bytes.Buffer
	printVersion(&buf)
	out := buf.String()

	wantSchema := fmt.Sprintf("report schema v%d", report.Version)
	if !strings.Contains(out, "backwatch-server") {
		t.Errorf("version output %q missing binary name", out)
	}
	if !strings.Contains(out, wantSchema) {
		t.Errorf("version output %q missing %q", out, wantSchema)
	}
}

func TestRun_UnknownAndEmptySubcommand(t *testing.T) {
	cases := [][]string{
		nil,
		{"unknown"},
		{"agent-token"},
		{"agent-token", "unknown"},
	}

	for _, args := range cases {
		var stdout, stderr bytes.Buffer
		code := run(args, &stdout, &stderr)
		if code != 2 {
			t.Errorf("run(%v) exit code = %d, want 2", args, code)
		}
		if stderr.Len() == 0 {
			t.Errorf("run(%v) expected usage on stderr", args)
		}
	}
}

func TestRun_AgentTokenAdd(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "backwatch.db")
	cfgPath := filepath.Join(dir, "server.yaml")
	cfgContent := fmt.Sprintf("listen: \":0\"\ndb_path: %q\nadmin_password: \"secret\"\n", dbPath)
	if err := os.WriteFile(cfgPath, []byte(cfgContent), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	var stdout, stderr bytes.Buffer
	code := run([]string{"agent-token", "add", "--name", "lab-pbs", "--config", cfgPath}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("run(agent-token add) exit code = %d, stderr: %s", code, stderr.String())
	}

	out := stdout.String()
	if !strings.Contains(out, "1") {
		t.Errorf("stdout %q missing new agent id", out)
	}
	if !strings.Contains(strings.ToLower(out), "will not be shown again") {
		t.Errorf("stdout %q missing one-time display warning", out)
	}

	// Extract token from output and verify its hash is stored in SQLite.
	var token string
	for _, line := range strings.Split(out, "\n") {
		if after, ok := strings.CutPrefix(line, "Token:"); ok {
			token = strings.TrimSpace(after)
		}
	}
	if token == "" {
		t.Fatalf("could not find Token line in stdout:\n%s", out)
	}
	if strings.Count(out, token) != 1 {
		t.Errorf("token appeared %d times in stdout, want exactly 1", strings.Count(out, token))
	}

	st, err := store.Open(context.Background(), dbPath)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()

	agent, err := st.AgentByTokenHash(context.Background(), ingest.HashToken(token))
	if err != nil {
		t.Fatalf("AgentByTokenHash: %v", err)
	}
	if !agent.Name.Valid || agent.Name.String != "lab-pbs" {
		t.Errorf("stored agent name = %+v, want lab-pbs", agent.Name)
	}
}

func TestRun_ServeRequiresAdminPassword(t *testing.T) {
	t.Setenv("BACKWATCH_SERVER_ADMIN_PASSWORD", "")
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "server.yaml")
	cfgContent := fmt.Sprintf("listen: \":0\"\ndb_path: %q\nadmin_password: \"\"\n", filepath.Join(dir, "db.sqlite"))
	if err := os.WriteFile(cfgPath, []byte(cfgContent), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	var stdout, stderr bytes.Buffer
	code := run([]string{"serve", "--config", cfgPath}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("run(serve without password) exit code = %d, want 1", code)
	}
}

func TestRun_ServeLogsRedactedConfigAndExitsOnListenError(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "server.yaml")
	const secretPass = "super-secret-password-123"
	cfgContent := fmt.Sprintf("listen: \"127.0.0.1:-1\"\ndb_path: %q\nadmin_password: %q\n", filepath.Join(dir, "db.sqlite"), secretPass)
	if err := os.WriteFile(cfgPath, []byte(cfgContent), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	var stdout, stderr bytes.Buffer
	code := run([]string{"serve", "--config", cfgPath}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("run(serve invalid listen) exit code = %d, want 1", code)
	}
	logs := stderr.String()
	if strings.Contains(logs, secretPass) {
		t.Fatalf("server logs leaked admin_password: %s", logs)
	}
	if !strings.Contains(logs, "AdminPassword:") {
		t.Errorf("server logs missing redacted config: %s", logs)
	}
}

func TestServeWithShutdown(t *testing.T) {
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, nil))

	srv := &http.Server{
		Addr:              "127.0.0.1:0",
		Handler:           http.NewServeMux(),
		ReadHeaderTimeout: readHeaderTimeout,
	}

	ctx, cancel := context.WithCancel(context.Background())
	// Cancel shortly after starting so ListenAndServe runs and then shuts down cleanly.
	go func() {
		time.Sleep(25 * time.Millisecond)
		cancel()
	}()

	if err := serveWithShutdown(ctx, srv, logger); err != nil {
		t.Fatalf("serveWithShutdown: %v", err)
	}
	logs := logBuf.String()
	if !strings.Contains(logs, "server listening") || !strings.Contains(logs, "server stopped") {
		t.Errorf("expected start/stop logs, got: %s", logs)
	}
}
