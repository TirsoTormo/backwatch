package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/TirsoTormo/backwatch/server/internal/alerts"
	"github.com/TirsoTormo/backwatch/server/internal/config"
	"github.com/TirsoTormo/backwatch/server/internal/ingest"
	"github.com/TirsoTormo/backwatch/server/internal/notify"
	"github.com/TirsoTormo/backwatch/server/internal/rules"
	"github.com/TirsoTormo/backwatch/server/internal/store"
	"github.com/TirsoTormo/backwatch/shared/report"
)

type fakeNotifier struct {
	mu   sync.Mutex
	msgs []notify.Message
}

func (f *fakeNotifier) Name() string { return "fake" }
func (f *fakeNotifier) Notify(_ context.Context, m notify.Message) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.msgs = append(f.msgs, m)
	return nil
}
func (f *fakeNotifier) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.msgs)
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func TestBuildNotifier(t *testing.T) {
	empty := buildNotifier(config.Config{})
	if len(empty.Notifiers) != 0 {
		t.Errorf("no config should yield 0 notifiers, got %d", len(empty.Notifiers))
	}

	cfg := config.Config{Notifiers: []config.NotifierConfig{
		{Type: "telegram", ChatID: "1"},
		{Type: "email", SMTPHost: "h", From: "a@b.c", To: []string{"x@y.z"}},
	}}
	mn := buildNotifier(cfg)
	if len(mn.Notifiers) != 2 {
		t.Fatalf("expected 2 notifiers, got %d", len(mn.Notifiers))
	}
	if mn.Notifiers[0].Name() != "telegram" || mn.Notifiers[1].Name() != "email" {
		t.Errorf("notifier names = %q,%q", mn.Notifiers[0].Name(), mn.Notifiers[1].Name())
	}
}

// TestEndToEnd_ReportToAlert exercises the full path: an authenticated report
// over HTTP is persisted and evaluated, then the alert engine turns a resulting
// condition into exactly one firing notification delivered to a fake channel —
// and a second dispatch with no change is deduped.
func TestEndToEnd_ReportToAlert(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "e2e.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	rulesEng := rules.New(st)
	alertEng := alerts.New(st, rulesEng)

	token, err := ingest.GenerateToken()
	if err != nil {
		t.Fatalf("token: %v", err)
	}
	if _, err := st.AddAgent(ctx, "lab", ingest.HashToken(token)); err != nil {
		t.Fatalf("add agent: %v", err)
	}

	// The mux uses the rules engine as the ingest evaluator (persists state).
	srv := httptest.NewServer(newMux(st, rulesEng, "secret"))
	defer srv.Close()

	// A report with a datastore at 95% usage -> a disk_full condition.
	rep := report.Report{
		ReportVersion: report.Version,
		AgentID:       "lab",
		SentAt:        time.Now().UTC().Format(time.RFC3339),
		PBS:           report.PBSStatus{Node: "pbs", Reachable: true},
		Datastores: []report.Datastore{
			{Name: "tank", UsedBytes: 95, TotalBytes: 100},
		},
	}
	body, _ := json.Marshal(rep)
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/v1/reports", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST report: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST status = %d, want 202", resp.StatusCode)
	}

	fake := &fakeNotifier{}
	now := time.Now().UTC()

	// First dispatch: the disk_full condition fires exactly once.
	if err := dispatchAlerts(ctx, alertEng, fake, now, discardLogger()); err != nil {
		t.Fatalf("dispatchAlerts: %v", err)
	}
	if fake.count() != 1 {
		t.Fatalf("after first dispatch got %d notifications, want 1", fake.count())
	}
	got := fake.msgs[0]
	if !strings.Contains(got.Title, "disk_full") || got.Severity != "critical" {
		t.Errorf("unexpected notification: %+v", got)
	}

	// Second dispatch a minute later with no change: deduped, nothing new.
	if err := dispatchAlerts(ctx, alertEng, fake, now.Add(time.Minute), discardLogger()); err != nil {
		t.Fatalf("dispatchAlerts #2: %v", err)
	}
	if fake.count() != 1 {
		t.Errorf("after dedup dispatch got %d notifications, want still 1", fake.count())
	}
}
