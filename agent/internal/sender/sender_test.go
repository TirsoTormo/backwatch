package sender

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/TirsoTormo/backwatch/shared/report"
)

func sampleReport() report.Report {
	return report.Report{
		ReportVersion: report.Version,
		AgentID:       "agent-1",
		SentAt:        "2026-12-09T10:00:00Z",
		PBS:           report.PBSStatus{Node: "pbs01", Reachable: true},
		Datastores:    []report.Datastore{},
		Groups:        []report.Group{},
		FailedTasks:   []report.FailedTask{},
	}
}

func TestSend_PostsToRightPathWithBearerAndJSON(t *testing.T) {
	const token = "super-secret-token"

	var (
		gotPath   string
		gotAuth   string
		gotCT     string
		gotMethod string
		decoded   report.Report
		decodeErr error
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		gotCT = r.Header.Get("Content-Type")
		gotMethod = r.Method
		body, _ := io.ReadAll(r.Body)
		decodeErr = json.Unmarshal(body, &decoded)
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()

	// Trailing slash on the base URL must be trimmed, not doubled.
	if err := Send(context.Background(), srv.URL+"/", token, sampleReport()); err != nil {
		t.Fatalf("Send returned error: %v", err)
	}

	if gotMethod != http.MethodPost {
		t.Errorf("method = %q, want POST", gotMethod)
	}
	if gotPath != reportsPath {
		t.Errorf("path = %q, want %q", gotPath, reportsPath)
	}
	if gotAuth != "Bearer "+token {
		t.Errorf("auth header = %q, want Bearer <token>", gotAuth)
	}
	if gotCT != "application/json" {
		t.Errorf("content-type = %q, want application/json", gotCT)
	}
	if decodeErr != nil {
		t.Fatalf("server could not parse JSON body: %v", decodeErr)
	}
	if decoded.ReportVersion != report.Version || decoded.AgentID != "agent-1" {
		t.Errorf("round-tripped report wrong: %+v", decoded)
	}
}

func TestSend_Non2xxIsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "bad token", http.StatusUnauthorized)
	}))
	defer srv.Close()

	err := Send(context.Background(), srv.URL, "tok", sampleReport())
	if err == nil {
		t.Fatal("expected error on 401")
	}
	if !strings.Contains(err.Error(), "401") {
		t.Errorf("error should carry the status code: %v", err)
	}
	// The token must never appear in the error.
	if strings.Contains(err.Error(), "tok") && strings.Contains(err.Error(), "Bearer") {
		t.Errorf("error leaked token: %v", err)
	}
}

func TestSend_TokenNotInError(t *testing.T) {
	const token = "leaky-token-value"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "nope", http.StatusForbidden)
	}))
	defer srv.Close()

	err := Send(context.Background(), srv.URL, token, sampleReport())
	if err == nil {
		t.Fatal("expected error")
	}
	if strings.Contains(err.Error(), token) {
		t.Errorf("token leaked in error: %v", err)
	}
}
