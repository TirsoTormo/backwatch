package notify

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestNtfyNameAndDefaults(t *testing.T) {
	n := NewNtfy("", "backups", "", nil)
	if n.Name() != "ntfy" {
		t.Fatalf("Name() = %q, want %q", n.Name(), "ntfy")
	}
	if n.Client == nil || n.Client.Timeout != 10*time.Second {
		t.Fatalf("Client = %+v, want non-nil client with 10s timeout", n.Client)
	}
	if n.Server != defaultNtfyServer {
		t.Fatalf("Server = %q, want default %q", n.Server, defaultNtfyServer)
	}
}

func TestNtfyNotifySuccess(t *testing.T) {
	const token = "tk_SECRET_NTFY_TOKEN"
	var (
		gotMethod   string
		gotPath     string
		gotTitle    string
		gotPriority string
		gotAuth     string
		gotBody     string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotTitle = r.Header.Get("Title")
		gotPriority = r.Header.Get("Priority")
		gotAuth = r.Header.Get("Authorization")
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	n := NewNtfy(srv.URL, "backups", token, srv.Client())
	msg := Message{Title: "Backup failed", Body: "group vm/101 missed schedule", Severity: "critical"}
	if err := n.Notify(context.Background(), msg); err != nil {
		t.Fatalf("Notify() error: %v", err)
	}

	if gotMethod != http.MethodPost {
		t.Fatalf("method = %q, want POST", gotMethod)
	}
	if gotPath != "/backups" {
		t.Fatalf("path = %q, want /backups", gotPath)
	}
	if gotTitle != msg.Title {
		t.Fatalf("Title header = %q, want %q", gotTitle, msg.Title)
	}
	if gotPriority != "urgent" {
		t.Fatalf("Priority header = %q, want urgent", gotPriority)
	}
	if gotAuth != "Bearer "+token {
		t.Fatalf("Authorization = %q, want Bearer <token>", gotAuth)
	}
	if !strings.Contains(gotBody, msg.Body) {
		t.Fatalf("body = %q, want to contain %q", gotBody, msg.Body)
	}
}

func TestNtfyNoTokenOmitsAuth(t *testing.T) {
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	n := NewNtfy(srv.URL, "t", "", srv.Client())
	if err := n.Notify(context.Background(), Message{Title: "x", Body: "y"}); err != nil {
		t.Fatalf("Notify() error: %v", err)
	}
	if gotAuth != "" {
		t.Fatalf("Authorization = %q, want empty when no token", gotAuth)
	}
}

func TestNtfyNon2xxAndTokenRedaction(t *testing.T) {
	const token = "tk_VERY_SECRET"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte("denied for " + token))
	}))
	defer srv.Close()

	n := NewNtfy(srv.URL, "t", token, srv.Client())
	err := n.Notify(context.Background(), Message{Title: "x"})
	if err == nil {
		t.Fatal("expected error for 403, got nil")
	}
	if strings.Contains(err.Error(), token) {
		t.Fatalf("error leaked token: %q", err.Error())
	}
}

func TestNtfyValidation(t *testing.T) {
	n := NewNtfy("https://ntfy.sh", "", "", nil)
	if err := n.Notify(context.Background(), Message{Title: "x"}); err == nil {
		t.Fatal("expected validation error for missing topic, got nil")
	}
}
