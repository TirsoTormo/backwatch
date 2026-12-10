package notify

import (
	"context"
	"errors"
	"net/smtp"
	"strings"
	"testing"
)

func TestEmailName(t *testing.T) {
	e := NewEmail("smtp.example.com", 587, "user", "pass", "from@example.com", []string{"to@example.com"})
	if e.Name() != "email" {
		t.Fatalf("Name() = %q, want %q", e.Name(), "email")
	}
}

func TestEmailNotifyWithAuth(t *testing.T) {
	var (
		gotAddr string
		gotAuth smtp.Auth
		gotFrom string
		gotTo   []string
		gotMsg  []byte
	)

	e := NewEmail(
		"smtp.example.com",
		587,
		"mailer",
		"super-secret-password",
		"alerts@example.com",
		[]string{"admin@example.com", "ops@example.com"},
	)
	e.send = func(addr string, a smtp.Auth, from string, to []string, msg []byte) error {
		gotAddr = addr
		gotAuth = a
		gotFrom = from
		gotTo = append([]string(nil), to...)
		gotMsg = append([]byte(nil), msg...)
		return nil
	}

	msg := Message{
		Title:    "Datastore near full",
		Body:     "datastore main at 87%\ncheck retention",
		Severity: "warning",
	}
	if err := e.Notify(context.Background(), msg); err != nil {
		t.Fatalf("Notify() unexpected error: %v", err)
	}

	if gotAddr != "smtp.example.com:587" {
		t.Fatalf("addr = %q, want %q", gotAddr, "smtp.example.com:587")
	}
	if gotAuth == nil {
		t.Fatal("expected non-nil smtp.Auth when Username is set")
	}
	if gotFrom != "alerts@example.com" {
		t.Fatalf("from = %q, want %q", gotFrom, "alerts@example.com")
	}
	if len(gotTo) != 2 || gotTo[0] != "admin@example.com" || gotTo[1] != "ops@example.com" {
		t.Fatalf("to = %v, want [admin@example.com ops@example.com]", gotTo)
	}

	raw := string(gotMsg)
	for _, want := range []string{
		"From: alerts@example.com\r\n",
		"To: admin@example.com, ops@example.com\r\n",
		"Subject: [WARNING] Datastore near full\r\n",
		"Date: ",
		"MIME-Version: 1.0\r\n",
		"Content-Type: text/plain; charset=utf-8\r\n",
		"\r\n\r\n",
		"datastore main at 87%\r\ncheck retention",
	} {
		if !strings.Contains(raw, want) {
			t.Fatalf("message missing %q;\ngot:\n%s", want, raw)
		}
	}
}

func TestEmailNotifyWithoutAuth(t *testing.T) {
	gotAuth := smtp.PlainAuth("", "dummy", "dummy", "dummy")

	e := NewEmail("localhost", 25, "", "", "alerts@example.com", []string{"admin@example.com"})
	e.send = func(addr string, a smtp.Auth, from string, to []string, msg []byte) error {
		gotAuth = a
		return nil
	}

	if err := e.Notify(context.Background(), Message{Title: "Hello", Body: "World"}); err != nil {
		t.Fatalf("Notify() error: %v", err)
	}
	if gotAuth != nil {
		t.Fatalf("expected nil auth when Username is empty, got %#v", gotAuth)
	}
}

func TestEmailErrorRedactsPassword(t *testing.T) {
	const password = "very-secret-smtp-password"

	e := NewEmail("smtp.example.com", 587, "mailer", password, "alerts@example.com", []string{"admin@example.com"})
	e.send = func(addr string, a smtp.Auth, from string, to []string, msg []byte) error {
		return errors.New("535 authentication failed using " + password)
	}

	err := e.Notify(context.Background(), Message{Title: "Test", Body: "Body"})
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if strings.Contains(err.Error(), password) {
		t.Fatalf("returned error leaked password: %q", err.Error())
	}
}

func TestEmailCancelledContextAndValidation(t *testing.T) {
	e := NewEmail("smtp.example.com", 587, "", "", "alerts@example.com", []string{"admin@example.com"})
	called := false
	e.send = func(addr string, a smtp.Auth, from string, to []string, msg []byte) error {
		called = true
		return nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := e.Notify(ctx, Message{Title: "Test", Body: "Body"})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if called {
		t.Fatal("send should not be called when context is already cancelled")
	}

	bad := []*Email{
		NewEmail("", 587, "", "", "a@b", []string{"c@d"}),
		NewEmail("smtp.example.com", 0, "", "", "a@b", []string{"c@d"}),
		NewEmail("smtp.example.com", 587, "", "", "", []string{"c@d"}),
		NewEmail("smtp.example.com", 587, "", "", "a@b", nil),
	}
	for i, item := range bad {
		if err := item.Notify(context.Background(), Message{Title: "x"}); err == nil {
			t.Fatalf("case %d: expected validation error, got nil", i)
		}
	}
}
