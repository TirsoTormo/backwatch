package main

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/TirsoTormo/backwatch/agent/internal/config"
	"github.com/TirsoTormo/backwatch/agent/internal/pbs"
	"github.com/TirsoTormo/backwatch/agent/internal/pbs/fakepbs"
	"github.com/TirsoTormo/backwatch/shared/report"
)

// TestRunOnce_EndToEnd wires a single poll cycle through the real pbs.Client
// against fakepbs and a real sender.Send against an httptest server, then
// asserts the server received exactly one valid report built from the fake's
// data.
func TestRunOnce_EndToEnd(t *testing.T) {
	fake := fakepbs.New()
	defer fake.Close()

	var (
		mu       sync.Mutex
		received []report.Report
		gotAuth  string
	)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/reports" {
			http.NotFound(w, r)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		gotAuth = r.Header.Get("Authorization")
		body, _ := io.ReadAll(r.Body)
		var rep report.Report
		if err := json.Unmarshal(body, &rep); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		received = append(received, rep)
		w.WriteHeader(http.StatusAccepted)
	}))
	defer backend.Close()

	client, err := pbs.NewClient(fake.URL(), "root@pam!agent", "secret", fake.Fingerprint())
	if err != nil {
		t.Fatalf("pbs.NewClient: %v", err)
	}

	cfg := config.Config{
		ServerURL:    backend.URL,
		PollInterval: time.Minute,
		PBS:          config.PBSConfig{BaseURL: fake.URL()},
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)

	runOnce(context.Background(), client, nil, cfg, "test-agent", now, logger)

	mu.Lock()
	defer mu.Unlock()
	if len(received) != 1 {
		t.Fatalf("server received %d reports, want 1", len(received))
	}
	rep := received[0]

	if rep.ReportVersion != report.Version {
		t.Errorf("ReportVersion = %d, want %d", rep.ReportVersion, report.Version)
	}
	if rep.AgentID != "test-agent" {
		t.Errorf("AgentID = %q, want test-agent", rep.AgentID)
	}
	if !rep.PBS.Reachable {
		t.Errorf("expected PBS reachable against fake, got error %q", rep.PBS.Error)
	}
	// fakepbs serves one datastore, three groups (vm/100, ct/200, vm/900), and
	// one failed backup task.
	if len(rep.Datastores) != 1 {
		t.Errorf("got %d datastores, want 1", len(rep.Datastores))
	}
	if len(rep.Groups) != 3 {
		t.Errorf("got %d groups, want 3: %+v", len(rep.Groups), rep.Groups)
	}
	if len(rep.FailedTasks) != 1 {
		t.Errorf("got %d failed tasks, want 1", len(rep.FailedTasks))
	}
	if gotAuth == "" {
		t.Errorf("expected Authorization header at server")
	}
}

// TestRunOnce_NilClientSendsUnreachable proves the alive-but-blind path: with a
// nil PBS client, runOnce still sends a Reachable=false report.
func TestRunOnce_NilClientSendsUnreachable(t *testing.T) {
	var (
		mu  sync.Mutex
		rep report.Report
		got bool
	)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &rep)
		got = true
		w.WriteHeader(http.StatusAccepted)
	}))
	defer backend.Close()

	cfg := config.Config{ServerURL: backend.URL}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	runOnce(context.Background(), nil, errExample{}, cfg, "blind-agent", time.Now(), logger)

	mu.Lock()
	defer mu.Unlock()
	if !got {
		t.Fatal("server received no report")
	}
	if rep.PBS.Reachable {
		t.Errorf("expected Reachable=false with nil client")
	}
	if rep.PBS.Error == "" {
		t.Errorf("expected a non-empty PBS error")
	}
	if rep.AgentID != "blind-agent" {
		t.Errorf("AgentID = %q, want blind-agent", rep.AgentID)
	}
}

type errExample struct{}

func (errExample) Error() string { return "fingerprint is empty" }
