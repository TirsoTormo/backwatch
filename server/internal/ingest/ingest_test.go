package ingest_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TirsoTormo/backwatch/server/internal/ingest"
	"github.com/TirsoTormo/backwatch/server/internal/store"
	"github.com/TirsoTormo/backwatch/shared/report"
)

type evalCall struct {
	agentID int64
	now     time.Time
}

type spyEvaluator struct {
	calls []evalCall
	err   error
}

func (s *spyEvaluator) Evaluate(_ context.Context, agentID int64, now time.Time) error {
	s.calls = append(s.calls, evalCall{agentID: agentID, now: now})
	return s.err
}

type testEnv struct {
	store   *store.Store
	agentID int64
	token   string
	eval    *spyEvaluator
	logs    *bytes.Buffer
	handler http.Handler
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	tok, err := ingest.GenerateToken()
	if err != nil {
		t.Fatalf("generate token: %v", err)
	}
	agentID, err := st.AddAgent(ctx, "test-agent", ingest.HashToken(tok))
	if err != nil {
		t.Fatalf("add agent: %v", err)
	}

	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	eval := &spyEvaluator{}
	h := ingest.Handler(st, eval, logger)

	return &testEnv{
		store:   st,
		agentID: agentID,
		token:   tok,
		eval:    eval,
		logs:    &logs,
		handler: h,
	}
}

func validReport() report.Report {
	return report.Report{
		ReportVersion: report.Version,
		AgentID:       "pve-homelab",
		SentAt:        "2026-12-10T10:00:00Z",
		PBS: report.PBSStatus{
			Node:      "pbs1",
			Reachable: true,
		},
		Datastores: []report.Datastore{
			{
				Name:            "tank",
				UsedBytes:       1024 * 1024,
				TotalBytes:      10 * 1024 * 1024,
				EstimatedFullAt: "2027-06-01T00:00:00Z",
			},
			{
				Name:       "cold",
				UsedBytes:  512,
				TotalBytes: 2048,
			},
		},
		Groups: []report.Group{
			{
				Datastore:             "tank",
				Namespace:             "prod",
				BackupType:            "vm",
				BackupID:              "100",
				SnapshotCount:         5,
				LastSnapshotAt:        "2026-12-10T09:55:00Z",
				LastSnapshotSizeBytes: 4096,
				RecentIntervalsSec:    []int64{3600, 3600},
				LastVerifyState:       "ok",
				LastVerifyAt:          "2026-12-10T09:56:00Z",
			},
			{
				Datastore:     "tank",
				Namespace:     "",
				BackupType:    "ct",
				BackupID:      "200",
				SnapshotCount: 0,
			},
		},
		FailedTasks: []report.FailedTask{
			{
				UPID:    "UPID:pbs1:0001:0002:0003:backup:tank:root@pam:",
				Type:    "backup",
				Status:  "ERROR: connection reset",
				EndTime: "2026-12-10T09:50:00Z",
			},
		},
	}
}

func doReportRequest(t *testing.T, h http.Handler, method, authHeader string, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, "/api/v1/reports", bytes.NewReader(body))
	if authHeader != "" {
		req.Header.Set("Authorization", authHeader)
	}
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestGenerateAndHashToken(t *testing.T) {
	t1, err := ingest.GenerateToken()
	if err != nil {
		t.Fatalf("GenerateToken #1: %v", err)
	}
	t2, err := ingest.GenerateToken()
	if err != nil {
		t.Fatalf("GenerateToken #2: %v", err)
	}
	if t1 == t2 {
		t.Fatalf("expected unique tokens, got identical %q", t1)
	}

	raw, err := base64.RawURLEncoding.DecodeString(t1)
	if err != nil {
		t.Fatalf("token is not valid base64 RawURLEncoding: %v", err)
	}
	if len(raw) < 32 {
		t.Fatalf("expected >= 32 random bytes, got %d", len(raw))
	}

	h1 := ingest.HashToken(t1)
	h1Again := ingest.HashToken(t1)
	h2 := ingest.HashToken(t2)
	if len(h1) != 64 {
		t.Fatalf("expected 64-char SHA-256 hex digest, got %d (%q)", len(h1), h1)
	}
	if h1 != h1Again {
		t.Fatalf("HashToken not deterministic: %q != %q", h1, h1Again)
	}
	if h1 == h2 {
		t.Fatalf("different tokens produced identical hashes")
	}
}

func TestIngest_ValidReport(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()

	payload, err := json.Marshal(validReport())
	if err != nil {
		t.Fatalf("marshal report: %v", err)
	}

	rec := doReportRequest(t, env.handler, http.MethodPost, "Bearer "+env.token, payload)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want %d; body = %s", rec.Code, http.StatusAccepted, rec.Body.String())
	}

	var ack map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &ack); err != nil {
		t.Fatalf("unmarshal ack JSON: %v (body=%q)", err, rec.Body.String())
	}
	if ack["status"] != "accepted" {
		t.Fatalf("ack status = %q, want %q", ack["status"], "accepted")
	}

	// Verify persisted groups.
	groups, err := env.store.ListGroups(ctx)
	if err != nil {
		t.Fatalf("ListGroups: %v", err)
	}
	if len(groups) != 2 {
		t.Fatalf("len(groups) = %d, want 2", len(groups))
	}

	g0 := groups[0]
	if g0.AgentID != env.agentID || g0.Datastore != "tank" || g0.Namespace != "prod" || g0.BackupType != "vm" || g0.BackupID != "100" {
		t.Fatalf("unexpected group[0] identity: %+v", g0)
	}
	if !g0.LastSnapshotAt.Valid || g0.LastSnapshotAt.String != "2026-12-10T09:55:00Z" {
		t.Fatalf("unexpected g0.LastSnapshotAt: %+v", g0.LastSnapshotAt)
	}
	if !g0.LastSnapshotSize.Valid || g0.LastSnapshotSize.Int64 != 4096 {
		t.Fatalf("unexpected g0.LastSnapshotSize: %+v", g0.LastSnapshotSize)
	}
	if !g0.LastVerifyState.Valid || g0.LastVerifyState.String != "ok" {
		t.Fatalf("unexpected g0.LastVerifyState: %+v", g0.LastVerifyState)
	}
	if !g0.LastVerifyAt.Valid || g0.LastVerifyAt.String != "2026-12-10T09:56:00Z" {
		t.Fatalf("unexpected g0.LastVerifyAt: %+v", g0.LastVerifyAt)
	}
	if !g0.RecentIntervalsJSON.Valid || g0.RecentIntervalsJSON.String != "[3600,3600]" {
		t.Fatalf("unexpected g0.RecentIntervalsJSON: %+v", g0.RecentIntervalsJSON)
	}
	if !g0.SnapshotCount.Valid || g0.SnapshotCount.Int64 != 5 {
		t.Fatalf("unexpected g0.SnapshotCount: %+v", g0.SnapshotCount)
	}
	if g0.State.Valid || g0.StateSince.Valid || g0.PinnedIntervalSec.Valid {
		t.Fatalf("expected rule-engine fields left NULL, got State=%+v StateSince=%+v Pinned=%+v", g0.State, g0.StateSince, g0.PinnedIntervalSec)
	}

	sizes, err := env.store.RecentSizes(ctx, g0.ID, 10)
	if err != nil {
		t.Fatalf("RecentSizes(g0): %v", err)
	}
	if len(sizes) != 1 || sizes[0] != 4096 {
		t.Fatalf("RecentSizes(g0) = %v, want [4096]", sizes)
	}

	// Group with no snapshot: LastSnapshotSize/RecentIntervalsJSON should be NULL, SnapshotCount valid=true 0, no size history.
	g1 := groups[1]
	if g1.LastSnapshotAt.Valid || g1.LastSnapshotSize.Valid || g1.RecentIntervalsJSON.Valid {
		t.Fatalf("expected NULL snapshot/intervals on empty group, got %+v", g1)
	}
	if !g1.SnapshotCount.Valid || g1.SnapshotCount.Int64 != 0 {
		t.Fatalf("expected g1.SnapshotCount Valid=true Int64=0, got %+v", g1.SnapshotCount)
	}
	sizesEmpty, err := env.store.RecentSizes(ctx, g1.ID, 10)
	if err != nil {
		t.Fatalf("RecentSizes(g1): %v", err)
	}
	if len(sizesEmpty) != 0 {
		t.Fatalf("expected no size history for group without snapshot, got %v", sizesEmpty)
	}

	// Verify persisted datastores.
	ds, err := env.store.ListDatastores(ctx)
	if err != nil {
		t.Fatalf("ListDatastores: %v", err)
	}
	if len(ds) != 2 {
		t.Fatalf("len(datastores) = %d, want 2", len(ds))
	}
	if ds[0].Name != "tank" || !ds[0].UsedBytes.Valid || ds[0].UsedBytes.Int64 != 1024*1024 ||
		!ds[0].TotalBytes.Valid || ds[0].TotalBytes.Int64 != 10*1024*1024 ||
		!ds[0].EstimatedFullAt.Valid || ds[0].EstimatedFullAt.String != "2027-06-01T00:00:00Z" {
		t.Fatalf("unexpected datastore[0]: %+v", ds[0])
	}
	if ds[1].Name != "cold" || ds[1].EstimatedFullAt.Valid {
		t.Fatalf("unexpected datastore[1]: %+v", ds[1])
	}

	// Verify persisted failed tasks.
	fts, err := env.store.ListFailedTasks(ctx)
	if err != nil {
		t.Fatalf("ListFailedTasks: %v", err)
	}
	if len(fts) != 1 || fts[0].UPID != "UPID:pbs1:0001:0002:0003:backup:tank:root@pam:" ||
		!fts[0].Type.Valid || fts[0].Type.String != "backup" ||
		!fts[0].Status.Valid || fts[0].Status.String != "ERROR: connection reset" ||
		!fts[0].EndTime.Valid || fts[0].EndTime.String != "2026-12-10T09:50:00Z" {
		t.Fatalf("unexpected failed tasks: %+v", fts)
	}

	// Verify agent LastReportAt and PBS status updated.
	agent, err := env.store.AgentByTokenHash(ctx, ingest.HashToken(env.token))
	if err != nil {
		t.Fatalf("AgentByTokenHash: %v", err)
	}
	if !agent.LastReportAt.Valid || agent.LastReportAt.String == "" {
		t.Fatalf("expected agent LastReportAt to be set, got %+v", agent.LastReportAt)
	}
	if !agent.PBSReachable.Valid || !agent.PBSReachable.Bool {
		t.Fatalf("expected agent PBSReachable true, got %+v", agent.PBSReachable)
	}
	if agent.PBSError.Valid {
		t.Fatalf("expected agent PBSError NULL when reachable, got %+v", agent.PBSError)
	}
	if !agent.PBSCheckedAt.Valid || agent.PBSCheckedAt.String == "" {
		t.Fatalf("expected agent PBSCheckedAt to be set, got %+v", agent.PBSCheckedAt)
	}

	// Verify Evaluator was invoked after persist.
	if len(env.eval.calls) != 1 {
		t.Fatalf("eval calls = %d, want 1", len(env.eval.calls))
	}
	if env.eval.calls[0].agentID != env.agentID {
		t.Fatalf("eval agentID = %d, want %d", env.eval.calls[0].agentID, env.agentID)
	}
	if env.eval.calls[0].now.IsZero() {
		t.Fatalf("eval now should be non-zero")
	}
}

func TestIngest_UnknownToken(t *testing.T) {
	env := newTestEnv(t)
	payload, _ := json.Marshal(validReport())

	rec := doReportRequest(t, env.handler, http.MethodPost, "Bearer definitely-not-a-valid-token", payload)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusUnauthorized)
	}
	if len(env.eval.calls) != 0 {
		t.Fatalf("expected evaluator not to be called")
	}
}

func TestIngest_MissingOrInvalidAuthHeader(t *testing.T) {
	env := newTestEnv(t)
	payload, _ := json.Marshal(validReport())

	cases := []struct {
		name string
		auth string
	}{
		{"missing", ""},
		{"basic", "Basic dXNlcjpwYXNz"},
		{"bearer_no_token", "Bearer "},
		{"bearer_bare", "Bearer"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := doReportRequest(t, env.handler, http.MethodPost, tc.auth, payload)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want %d", rec.Code, http.StatusUnauthorized)
			}
		})
	}
}

func TestIngest_WrongReportVersion(t *testing.T) {
	env := newTestEnv(t)
	rep := validReport()
	rep.ReportVersion = 999
	payload, _ := json.Marshal(rep)

	rec := doReportRequest(t, env.handler, http.MethodPost, "Bearer "+env.token, payload)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d; body = %s", rec.Code, http.StatusBadRequest, rec.Body.String())
	}
	if !strings.Contains(strings.ToLower(rec.Body.String()), "version") {
		t.Fatalf("expected clear version error in body, got %q", rec.Body.String())
	}
	if !strings.Contains(env.logs.String(), "999") {
		t.Fatalf("expected wrong report version to be logged, got %q", env.logs.String())
	}
	if len(env.eval.calls) != 0 {
		t.Fatalf("expected evaluator not to be called on bad report_version")
	}
}

func TestIngest_MalformedJSON(t *testing.T) {
	env := newTestEnv(t)

	rec := doReportRequest(t, env.handler, http.MethodPost, "Bearer "+env.token, []byte(`{"report_version":`))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusBadRequest)
	}
	if len(env.eval.calls) != 0 {
		t.Fatalf("expected evaluator not to be called on malformed JSON")
	}
}

func TestIngest_MethodNotAllowed(t *testing.T) {
	env := newTestEnv(t)

	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
		t.Run(method, func(t *testing.T) {
			rec := doReportRequest(t, env.handler, method, "Bearer "+env.token, nil)
			if rec.Code != http.StatusMethodNotAllowed {
				t.Fatalf("method %s: status = %d, want %d", method, rec.Code, http.StatusMethodNotAllowed)
			}
		})
	}
}

func TestIngest_TokenNeverLogged(t *testing.T) {
	env := newTestEnv(t)
	payload, _ := json.Marshal(validReport())
	badToken := "super-secret-agent-token-xyz-12345"
	badHash := ingest.HashToken(badToken)

	rec := doReportRequest(t, env.handler, http.MethodPost, "Bearer "+badToken, payload)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusUnauthorized)
	}
	if strings.Contains(rec.Body.String(), badToken) || strings.Contains(rec.Body.String(), badHash) {
		t.Fatalf("response body leaked token or hash: %q", rec.Body.String())
	}
	logged := env.logs.String()
	if strings.Contains(logged, badToken) {
		t.Fatalf("logs leaked presented token: %q", logged)
	}
	if strings.Contains(logged, badHash) {
		t.Fatalf("logs leaked token hash: %q", logged)
	}
}

func TestIngest_EvaluatorErrorStillAccepts(t *testing.T) {
	env := newTestEnv(t)
	env.eval.err = errors.New("rule engine exploded")

	payload, _ := json.Marshal(validReport())
	rec := doReportRequest(t, env.handler, http.MethodPost, "Bearer "+env.token, payload)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want %d; body = %s", rec.Code, http.StatusAccepted, rec.Body.String())
	}

	if len(env.eval.calls) != 1 {
		t.Fatalf("expected evaluator to be called once, got %d", len(env.eval.calls))
	}
	if !strings.Contains(env.logs.String(), "rule engine exploded") {
		t.Fatalf("expected evaluator error to be logged, got %q", env.logs.String())
	}

	// Report should still be persisted.
	agent, err := env.store.AgentByTokenHash(context.Background(), ingest.HashToken(env.token))
	if err != nil {
		t.Fatalf("AgentByTokenHash: %v", err)
	}
	if !agent.LastReportAt.Valid {
		t.Fatalf("expected LastReportAt to be set even when Evaluator fails")
	}
}

func TestIngest_PBSUnreachable(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()

	rep := validReport()
	rep.PBS = report.PBSStatus{
		Node:      "pbs1",
		Reachable: false,
		Error:     "certificate fingerprint mismatch",
	}
	payload, err := json.Marshal(rep)
	if err != nil {
		t.Fatalf("marshal report: %v", err)
	}

	rec := doReportRequest(t, env.handler, http.MethodPost, "Bearer "+env.token, payload)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want %d; body = %s", rec.Code, http.StatusAccepted, rec.Body.String())
	}

	agent, err := env.store.AgentByTokenHash(ctx, ingest.HashToken(env.token))
	if err != nil {
		t.Fatalf("AgentByTokenHash: %v", err)
	}
	if !agent.PBSReachable.Valid || agent.PBSReachable.Bool {
		t.Fatalf("expected PBSReachable valid=true bool=false, got %+v", agent.PBSReachable)
	}
	if !agent.PBSError.Valid || agent.PBSError.String != "certificate fingerprint mismatch" {
		t.Fatalf("expected PBSError %q, got %+v", "certificate fingerprint mismatch", agent.PBSError)
	}
	if !agent.PBSCheckedAt.Valid || agent.PBSCheckedAt.String == "" {
		t.Fatalf("expected PBSCheckedAt to be set, got %+v", agent.PBSCheckedAt)
	}
}
