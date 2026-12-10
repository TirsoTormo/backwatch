package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// Webhook posts a generic JSON notification to a user-supplied URL, for custom
// integrations. An optional Authorization header value is sent verbatim and is
// treated as a secret: it never appears in returned errors.
type Webhook struct {
	URL        string
	AuthHeader string // optional; sent as the Authorization header value if set
	Client     *http.Client
}

// NewWebhook constructs a Webhook notifier. A nil client gets a default
// 10-second-timeout client.
func NewWebhook(rawURL, authHeader string, client *http.Client) *Webhook {
	if client == nil {
		client = &http.Client{Timeout: defaultNotifyTimeout}
	}
	return &Webhook{URL: rawURL, AuthHeader: authHeader, Client: client}
}

// Name returns the notifier identifier "webhook".
func (wh *Webhook) Name() string { return "webhook" }

// Notify POSTs m to the configured URL as {"title","body","severity"}. If an
// auth header is set it is sent as Authorization. Errors never contain it.
func (wh *Webhook) Notify(ctx context.Context, m Message) error {
	if strings.TrimSpace(wh.URL) == "" {
		return errors.New("webhook: missing URL")
	}

	client := wh.Client
	if client == nil {
		client = &http.Client{Timeout: defaultNotifyTimeout}
	}

	payload := struct {
		Title    string `json:"title"`
		Body     string `json:"body"`
		Severity string `json:"severity"`
	}{Title: m.Title, Body: m.Body, Severity: m.Severity}
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("webhook marshal payload: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, wh.URL, bytes.NewReader(body))
	if err != nil {
		return wh.safeError("webhook build request", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if wh.AuthHeader != "" {
		req.Header.Set("Authorization", wh.AuthHeader)
	}

	resp, err := client.Do(req)
	if err != nil {
		return wh.safeError("webhook send", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippetBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		snippet := redactSecret(strings.TrimSpace(string(snippetBytes)), wh.AuthHeader)
		if snippet != "" {
			return fmt.Errorf("webhook returned status %d: %s", resp.StatusCode, snippet)
		}
		return fmt.Errorf("webhook returned status %d", resp.StatusCode)
	}

	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	return nil
}

func (wh *Webhook) safeError(prefix string, err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		err = urlErr.Err
	}
	return redactError(fmt.Errorf("%s: %w", prefix, err), wh.AuthHeader)
}
