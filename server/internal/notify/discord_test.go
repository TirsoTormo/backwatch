package notify

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestDiscordNameAndDefaults(t *testing.T) {
	d := NewDiscord("https://discord.com/api/webhooks/1/abc", nil)
	if d.Name() != "discord" {
		t.Fatalf("Name() = %q, want discord", d.Name())
	}
	if d.Client == nil || d.Client.Timeout != 10*time.Second {
		t.Fatalf("Client = %+v, want non-nil client with 10s timeout", d.Client)
	}
}

func TestDiscordNotifySuccess(t *testing.T) {
	var (
		gotMethod      string
		gotContentType string
		gotPayload     struct {
			Content string `json:"content"`
		}
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotContentType = r.Header.Get("Content-Type")
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &gotPayload)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	d := NewDiscord(srv.URL, srv.Client())
	msg := Message{Title: "Backup failed", Body: "group vm/101 missed schedule", Severity: "critical"}
	if err := d.Notify(context.Background(), msg); err != nil {
		t.Fatalf("Notify() error: %v", err)
	}
	if gotMethod != http.MethodPost {
		t.Fatalf("method = %q, want POST", gotMethod)
	}
	if !strings.HasPrefix(gotContentType, "application/json") {
		t.Fatalf("Content-Type = %q, want application/json", gotContentType)
	}
	if !strings.Contains(gotPayload.Content, msg.Title) || !strings.Contains(gotPayload.Content, msg.Body) {
		t.Fatalf("content = %q, want title %q and body %q", gotPayload.Content, msg.Title, msg.Body)
	}
}

func TestDiscordTruncatesTo2000(t *testing.T) {
	var gotContent string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var p struct {
			Content string `json:"content"`
		}
		_ = json.Unmarshal(b, &p)
		gotContent = p.Content
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	d := NewDiscord(srv.URL, srv.Client())
	long := strings.Repeat("x", 5000)
	if err := d.Notify(context.Background(), Message{Body: long}); err != nil {
		t.Fatalf("Notify() error: %v", err)
	}
	if len([]rune(gotContent)) > 2000 {
		t.Fatalf("content length = %d runes, want <= 2000", len([]rune(gotContent)))
	}
}

func TestDiscordNon2xxAndURLRedaction(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte("bad request"))
	}))
	defer srv.Close()

	// The webhook URL itself is the secret; it must not appear in errors.
	d := NewDiscord(srv.URL, srv.Client())
	err := d.Notify(context.Background(), Message{Title: "x"})
	if err == nil {
		t.Fatal("expected error for 400, got nil")
	}
	if strings.Contains(err.Error(), srv.URL) {
		t.Fatalf("error leaked webhook URL: %q", err.Error())
	}
}

func TestDiscordValidation(t *testing.T) {
	d := NewDiscord("", nil)
	if err := d.Notify(context.Background(), Message{Title: "x"}); err == nil {
		t.Fatal("expected validation error for missing webhook URL, got nil")
	}
}
