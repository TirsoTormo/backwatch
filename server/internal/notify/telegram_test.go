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

func TestTelegramNameAndDefaults(t *testing.T) {
	tg := NewTelegram("tok", "12345", nil)
	if tg.Name() != "telegram" {
		t.Fatalf("Name() = %q, want %q", tg.Name(), "telegram")
	}
	if tg.Client == nil || tg.Client.Timeout != 10*time.Second {
		t.Fatalf("Client = %+v, want non-nil client with 10s timeout", tg.Client)
	}
	if tg.baseURL != defaultTelegramBaseURL {
		t.Fatalf("baseURL = %q, want %q", tg.baseURL, defaultTelegramBaseURL)
	}
}

func TestTelegramNotifySuccess(t *testing.T) {
	const token = "123456:ABC-DEF-SECRET"
	const chatID = "-100998877"

	var (
		gotMethod      string
		gotPath        string
		gotContentType string
		gotPayload     struct {
			ChatID string `json:"chat_id"`
			Text   string `json:"text"`
		}
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotContentType = r.Header.Get("Content-Type")
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		if err := json.Unmarshal(body, &gotPayload); err != nil {
			t.Fatalf("unmarshal payload: %v", err)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	tg := NewTelegram(token, chatID, srv.Client())
	tg.baseURL = srv.URL

	msg := Message{
		Title:    "Backup failed",
		Body:     "group vm/101 missed schedule",
		Severity: "critical",
	}
	if err := tg.Notify(context.Background(), msg); err != nil {
		t.Fatalf("Notify() error: %v", err)
	}

	if gotMethod != http.MethodPost {
		t.Fatalf("method = %q, want POST", gotMethod)
	}
	if gotPath != "/bot"+token+"/sendMessage" {
		t.Fatalf("path = %q, want %q", gotPath, "/bot"+token+"/sendMessage")
	}
	if !strings.HasPrefix(gotContentType, "application/json") {
		t.Fatalf("Content-Type = %q, want application/json", gotContentType)
	}
	if gotPayload.ChatID != chatID {
		t.Fatalf("chat_id = %q, want %q", gotPayload.ChatID, chatID)
	}
	if !strings.Contains(gotPayload.Text, msg.Title) || !strings.Contains(gotPayload.Text, msg.Body) {
		t.Fatalf("text = %q, expected to contain title %q and body %q", gotPayload.Text, msg.Title, msg.Body)
	}
}

func TestTelegramNon2xxAndTokenRedaction(t *testing.T) {
	const token = "999888:VERY_SECRET_BOT_TOKEN"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		// Even if an upstream error message echoes the token, Notify must redact it.
		_, _ = w.Write([]byte(`{"ok":false,"description":"Unauthorized for ` + token + `"}`))
	}))
	defer srv.Close()

	tg := NewTelegram(token, "42", srv.Client())
	tg.baseURL = srv.URL

	err := tg.Notify(context.Background(), Message{Title: "Test", Body: "Body"})
	if err == nil {
		t.Fatal("expected error for 401 response, got nil")
	}
	if strings.Contains(err.Error(), token) {
		t.Fatalf("returned error leaked token: %q", err.Error())
	}
}

func TestTelegramTransportErrorRedactsToken(t *testing.T) {
	const token = "777666:TRANSPORT_SECRET_TOKEN"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	srvURL := srv.URL
	srv.Close() // Force connection refused so http.Client wraps *url.Error containing full URL.

	tg := NewTelegram(token, "42", srv.Client())
	tg.baseURL = srvURL

	err := tg.Notify(context.Background(), Message{Title: "Test", Body: "Body"})
	if err == nil {
		t.Fatal("expected transport error, got nil")
	}
	if strings.Contains(err.Error(), token) {
		t.Fatalf("transport error leaked token: %q", err.Error())
	}
}

func TestTelegramValidation(t *testing.T) {
	tests := []struct {
		name   string
		token  string
		chatID string
	}{
		{name: "missing token", token: "", chatID: "123"},
		{name: "missing chatID", token: "tok", chatID: ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tg := NewTelegram(tc.token, tc.chatID, nil)
			if err := tg.Notify(context.Background(), Message{Title: "x"}); err == nil {
				t.Fatal("expected validation error, got nil")
			}
		})
	}
}
