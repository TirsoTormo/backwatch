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

func TestWebhookNameAndDefaults(t *testing.T) {
	w := NewWebhook("https://example.com/hook", "", nil)
	if w.Name() != "webhook" {
		t.Fatalf("Name() = %q, want webhook", w.Name())
	}
	if w.Client == nil || w.Client.Timeout != 10*time.Second {
		t.Fatalf("Client = %+v, want non-nil client with 10s timeout", w.Client)
	}
}

func TestWebhookNotifySuccess(t *testing.T) {
	var (
		gotMethod string
		gotAuth   string
		gotBody   struct {
			Title    string `json:"title"`
			Body     string `json:"body"`
			Severity string `json:"severity"`
		}
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotAuth = r.Header.Get("Authorization")
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &gotBody)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	wh := NewWebhook(srv.URL, "Bearer sekret", srv.Client())
	msg := Message{Title: "Backup failed", Body: "vm/101 late", Severity: "warning"}
	if err := wh.Notify(context.Background(), msg); err != nil {
		t.Fatalf("Notify() error: %v", err)
	}
	if gotMethod != http.MethodPost {
		t.Fatalf("method = %q, want POST", gotMethod)
	}
	if gotAuth != "Bearer sekret" {
		t.Fatalf("Authorization = %q, want the configured header", gotAuth)
	}
	if gotBody.Title != msg.Title || gotBody.Body != msg.Body || gotBody.Severity != msg.Severity {
		t.Fatalf("payload = %+v, want title/body/severity from message", gotBody)
	}
}

func TestWebhookNoAuthHeaderWhenUnset(t *testing.T) {
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	wh := NewWebhook(srv.URL, "", srv.Client())
	if err := wh.Notify(context.Background(), Message{Title: "x"}); err != nil {
		t.Fatalf("Notify() error: %v", err)
	}
	if gotAuth != "" {
		t.Fatalf("Authorization = %q, want empty when unset", gotAuth)
	}
}

func TestWebhookNon2xxAndAuthRedaction(t *testing.T) {
	const auth = "Bearer VERY_SECRET_HEADER"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("server said " + auth))
	}))
	defer srv.Close()

	wh := NewWebhook(srv.URL, auth, srv.Client())
	err := wh.Notify(context.Background(), Message{Title: "x"})
	if err == nil {
		t.Fatal("expected error for 500, got nil")
	}
	if strings.Contains(err.Error(), auth) {
		t.Fatalf("error leaked auth header: %q", err.Error())
	}
}

func TestWebhookValidation(t *testing.T) {
	wh := NewWebhook("", "", nil)
	if err := wh.Notify(context.Background(), Message{Title: "x"}); err == nil {
		t.Fatal("expected validation error for missing URL, got nil")
	}
}
