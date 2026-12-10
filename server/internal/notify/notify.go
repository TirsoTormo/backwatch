// Package notify provides a channel-agnostic notification transport layer.
//
// It defines the Notifier interface, MultiNotifier fan-out with per-channel
// timeouts and error isolation, and concrete Telegram and SMTP email
// implementations using stdlib packages only. Secrets (bot tokens, SMTP
// passwords) are never logged or returned in errors.
package notify

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

const defaultNotifyTimeout = 10 * time.Second

// Message is a channel-agnostic notification payload. Metadata only.
type Message struct {
	Title    string // short one-line subject
	Body     string // plain-text body (may be multi-line)
	Severity string // "info" | "warning" | "critical" (for optional emoji/prefix)
}

// Notifier delivers a Message to a single notification channel.
type Notifier interface {
	Name() string
	Notify(ctx context.Context, m Message) error
}

// MultiNotifier fans out a Message to every configured Notifier, isolating
// failures and enforcing an independent per-notifier timeout.
type MultiNotifier struct {
	Notifiers []Notifier
	Timeout   time.Duration // per-notifier; default 10s if zero
}

// Name returns the notifier identifier "multi".
func (mn *MultiNotifier) Name() string { return "multi" }

// Notify delivers m to every notifier sequentially, giving each an independent
// timeout context. Errors are collected with errors.Join so one failing or
// slow channel never prevents others from running.
func (mn *MultiNotifier) Notify(ctx context.Context, m Message) error {
	timeout := mn.perNotifierTimeout()
	var errs []error
	for _, n := range mn.Notifiers {
		if n == nil {
			continue
		}
		if err := notifyWithTimeout(ctx, n, m, timeout); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", n.Name(), err))
		}
	}
	return errors.Join(errs...)
}

func (mn *MultiNotifier) perNotifierTimeout() time.Duration {
	if mn.Timeout > 0 {
		return mn.Timeout
	}
	return defaultNotifyTimeout
}

func notifyWithTimeout(parent context.Context, n Notifier, m Message, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	return n.Notify(ctx, m)
}

func formatTitle(m Message) string {
	var prefix string
	switch strings.ToLower(strings.TrimSpace(m.Severity)) {
	case "critical":
		prefix = "[CRITICAL]"
	case "warning":
		prefix = "[WARNING]"
	case "info":
		prefix = "[INFO]"
	}
	if prefix == "" {
		return m.Title
	}
	if m.Title == "" {
		return prefix
	}
	return prefix + " " + m.Title
}

func formatText(m Message) string {
	title := formatTitle(m)
	switch {
	case title != "" && m.Body != "":
		return title + "\n" + m.Body
	case title != "":
		return title
	default:
		return m.Body
	}
}

func redactSecret(s, secret string) string {
	if secret == "" {
		return s
	}
	return strings.ReplaceAll(s, secret, "[REDACTED]")
}

func redactError(err error, secret string) error {
	if err == nil || secret == "" {
		return err
	}
	if strings.Contains(err.Error(), secret) {
		return errors.New(redactSecret(err.Error(), secret))
	}
	return err
}
