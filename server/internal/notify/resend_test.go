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

func TestResendNameAndDefaults(t *testing.T) {
	r := NewResend("re_key", "a@b.c", []string{"x@y.z"}, nil)
	if r.Name() != "resend" {
		t.Fatalf("Name() = %q, want resend", r.Name())
	}
	if r.Client == nil || r.Client.Timeout != 10*time.Second {
		t.Fatalf("Client = %+v, want non-nil client with 10s timeout", r.Client)
	}
	if r.endpoint != defaultResendEndpoint {
		t.Fatalf("endpoint = %q, want default %q", r.endpoint, defaultResendEndpoint)
	}
}

func TestResendNotifySuccess(t *testing.T) {
	const key = "re_SECRET_API_KEY"
	var (
		gotMethod string
		gotAuth   string
		gotCT     string
		gotBody   struct {
			From    string   `json:"from"`
			To      []string `json:"to"`
			Subject string   `json:"subject"`
			Text    string   `json:"text"`
		}
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotAuth = r.Header.Get("Authorization")
		gotCT = r.Header.Get("Content-Type")
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &gotBody)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"abc"}`))
	}))
	defer srv.Close()

	r := NewResend(key, "backwatch@example.com", []string{"ops@example.com"}, srv.Client())
	r.endpoint = srv.URL
	msg := Message{Title: "Backup failed", Body: "vm/101 missed schedule", Severity: "critical"}
	if err := r.Notify(context.Background(), msg); err != nil {
		t.Fatalf("Notify() error: %v", err)
	}
	if gotMethod != http.MethodPost {
		t.Fatalf("method = %q, want POST", gotMethod)
	}
	if gotAuth != "Bearer "+key {
		t.Fatalf("Authorization = %q, want Bearer <key>", gotAuth)
	}
	if !strings.HasPrefix(gotCT, "application/json") {
		t.Fatalf("Content-Type = %q, want application/json", gotCT)
	}
	if gotBody.From != "backwatch@example.com" || len(gotBody.To) != 1 || gotBody.To[0] != "ops@example.com" {
		t.Fatalf("from/to = %q / %v, unexpected", gotBody.From, gotBody.To)
	}
	if !strings.Contains(gotBody.Subject, msg.Title) {
		t.Fatalf("subject = %q, want to contain %q", gotBody.Subject, msg.Title)
	}
	if gotBody.Text != msg.Body {
		t.Fatalf("text = %q, want %q", gotBody.Text, msg.Body)
	}
}

func TestResendNon2xxAndKeyRedaction(t *testing.T) {
	const key = "re_VERY_SECRET"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte("invalid key " + key))
	}))
	defer srv.Close()

	r := NewResend(key, "a@b.c", []string{"x@y.z"}, srv.Client())
	r.endpoint = srv.URL
	err := r.Notify(context.Background(), Message{Title: "x"})
	if err == nil {
		t.Fatal("expected error for 401, got nil")
	}
	if strings.Contains(err.Error(), key) {
		t.Fatalf("error leaked API key: %q", err.Error())
	}
}

func TestResendValidation(t *testing.T) {
	tests := []struct {
		name string
		key  string
		from string
		to   []string
	}{
		{name: "missing key", key: "", from: "a@b.c", to: []string{"x@y.z"}},
		{name: "missing from", key: "re_k", from: "", to: []string{"x@y.z"}},
		{name: "missing to", key: "re_k", from: "a@b.c", to: nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := NewResend(tc.key, tc.from, tc.to, nil)
			if err := r.Notify(context.Background(), Message{Title: "x"}); err == nil {
				t.Fatal("expected validation error, got nil")
			}
		})
	}
}
