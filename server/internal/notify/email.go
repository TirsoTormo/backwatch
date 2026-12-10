package notify

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/smtp"
	"strconv"
	"strings"
	"time"
)

type sendMailFunc func(addr string, a smtp.Auth, from string, to []string, msg []byte) error

// Email sends plain-text RFC 5322 notifications over SMTP.
type Email struct {
	Host     string
	Port     int
	Username string
	Password string
	From     string
	To       []string
	send     sendMailFunc
}

// NewEmail constructs an Email notifier using net/smtp.SendMail as the default
// transport.
func NewEmail(host string, port int, username, password, from string, to []string) *Email {
	recipients := append([]string(nil), to...)
	return &Email{
		Host:     host,
		Port:     port,
		Username: username,
		Password: password,
		From:     from,
		To:       recipients,
		send:     smtp.SendMail,
	}
}

// Name returns the notifier identifier "email".
func (e *Email) Name() string { return "email" }

// Notify formats m as an RFC 5322 text/plain message and sends it via SMTP.
// Returned errors never contain the SMTP password.
func (e *Email) Notify(ctx context.Context, m Message) error {
	if e.Host == "" {
		return errors.New("email: missing SMTP host")
	}
	if e.Port <= 0 || e.Port > 65535 {
		return fmt.Errorf("email: invalid SMTP port %d", e.Port)
	}
	if e.From == "" {
		return errors.New("email: missing From address")
	}
	if len(e.To) == 0 {
		return errors.New("email: missing To recipients")
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("email send: %w", err)
	}

	addr := net.JoinHostPort(e.Host, strconv.Itoa(e.Port))
	var auth smtp.Auth
	if e.Username != "" {
		auth = smtp.PlainAuth("", e.Username, e.Password, e.Host)
	}

	msg := buildRFC5322Message(e.From, e.To, m, time.Now())

	send := e.send
	if send == nil {
		send = smtp.SendMail
	}
	if err := send(addr, auth, e.From, e.To, msg); err != nil {
		return redactError(fmt.Errorf("email send: %w", err), e.Password)
	}
	return nil
}

func buildRFC5322Message(from string, to []string, m Message, now time.Time) []byte {
	sanitizedTo := make([]string, len(to))
	for i, addr := range to {
		sanitizedTo[i] = sanitizeHeader(addr)
	}

	var buf bytes.Buffer
	fmt.Fprintf(&buf, "From: %s\r\n", sanitizeHeader(from))
	fmt.Fprintf(&buf, "To: %s\r\n", strings.Join(sanitizedTo, ", "))
	fmt.Fprintf(&buf, "Subject: %s\r\n", sanitizeHeader(formatTitle(m)))
	fmt.Fprintf(&buf, "Date: %s\r\n", now.UTC().Format(time.RFC1123Z))
	buf.WriteString("MIME-Version: 1.0\r\n")
	buf.WriteString("Content-Type: text/plain; charset=utf-8\r\n")
	buf.WriteString("\r\n")
	buf.WriteString(normalizeCRLF(m.Body))
	return buf.Bytes()
}

func sanitizeHeader(s string) string {
	return strings.NewReplacer("\r", "", "\n", " ").Replace(s)
}

func normalizeCRLF(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return strings.ReplaceAll(s, "\n", "\r\n")
}
