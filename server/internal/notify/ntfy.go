package notify

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

const defaultNtfyServer = "https://ntfy.sh"

// Ntfy sends notifications to an ntfy topic by POSTing the message body to
// <server>/<topic>, with the title and priority carried in headers. A token is
// sent as a Bearer credential for protected topics and never leaks into errors.
type Ntfy struct {
	Server string // ntfy base URL; defaults to https://ntfy.sh
	Topic  string
	Token  string // optional; Bearer auth for protected topics
	Client *http.Client
}

// NewNtfy constructs an Ntfy notifier. Empty server falls back to
// https://ntfy.sh; a nil client gets a default 10-second-timeout client.
func NewNtfy(server, topic, token string, client *http.Client) *Ntfy {
	if strings.TrimSpace(server) == "" {
		server = defaultNtfyServer
	}
	if client == nil {
		client = &http.Client{Timeout: defaultNotifyTimeout}
	}
	return &Ntfy{Server: server, Topic: topic, Token: token, Client: client}
}

// Name returns the notifier identifier "ntfy".
func (n *Ntfy) Name() string { return "ntfy" }

// Notify posts m to the configured ntfy topic. The body carries the message
// text, Title and Priority travel as headers, and a token (if set) is sent as
// Bearer auth. Returned errors never contain the token.
func (n *Ntfy) Notify(ctx context.Context, m Message) error {
	if strings.TrimSpace(n.Topic) == "" {
		return errors.New("ntfy: missing topic")
	}

	server := strings.TrimRight(n.Server, "/")
	if server == "" {
		server = defaultNtfyServer
	}
	client := n.Client
	if client == nil {
		client = &http.Client{Timeout: defaultNotifyTimeout}
	}

	body := m.Body
	if strings.TrimSpace(body) == "" {
		body = m.Title
	}

	endpoint := server + "/" + url.PathEscape(n.Topic)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader([]byte(body)))
	if err != nil {
		return n.safeError("ntfy build request", err)
	}
	if m.Title != "" {
		req.Header.Set("Title", m.Title)
	}
	if p := ntfyPriority(m.Severity); p != "" {
		req.Header.Set("Priority", p)
	}
	if n.Token != "" {
		req.Header.Set("Authorization", "Bearer "+n.Token)
	}

	resp, err := client.Do(req)
	if err != nil {
		return n.safeError("ntfy send", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippetBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		snippet := redactSecret(strings.TrimSpace(string(snippetBytes)), n.Token)
		if snippet != "" {
			return fmt.Errorf("ntfy returned status %d: %s", resp.StatusCode, snippet)
		}
		return fmt.Errorf("ntfy returned status %d", resp.StatusCode)
	}

	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	return nil
}

// ntfyPriority maps a Message severity to an ntfy named priority. An unknown or
// empty severity returns "" so no Priority header is sent (ntfy uses default).
func ntfyPriority(severity string) string {
	switch strings.ToLower(strings.TrimSpace(severity)) {
	case "critical":
		return "urgent"
	case "warning":
		return "high"
	case "info":
		return "default"
	default:
		return ""
	}
}

func (n *Ntfy) safeError(prefix string, err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		err = urlErr.Err
	}
	return redactError(fmt.Errorf("%s: %w", prefix, err), n.Token)
}
