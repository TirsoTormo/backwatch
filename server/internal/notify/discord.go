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

// discordMaxContent is Discord's hard limit on a webhook message's content.
const discordMaxContent = 2000

// Discord posts notifications to a Discord channel via an incoming webhook URL.
// The webhook URL embeds a token, so it is treated as a secret and never
// appears in returned errors.
type Discord struct {
	WebhookURL string
	Client     *http.Client
}

// NewDiscord constructs a Discord notifier. A nil client gets a default
// 10-second-timeout client.
func NewDiscord(webhookURL string, client *http.Client) *Discord {
	if client == nil {
		client = &http.Client{Timeout: defaultNotifyTimeout}
	}
	return &Discord{WebhookURL: webhookURL, Client: client}
}

// Name returns the notifier identifier "discord".
func (d *Discord) Name() string { return "discord" }

// Notify posts m to the Discord webhook as a {"content": ...} payload, truncated
// to Discord's 2000-character limit. Returned errors never contain the URL.
func (d *Discord) Notify(ctx context.Context, m Message) error {
	if strings.TrimSpace(d.WebhookURL) == "" {
		return errors.New("discord: missing webhook URL")
	}

	client := d.Client
	if client == nil {
		client = &http.Client{Timeout: defaultNotifyTimeout}
	}

	content := truncateRunes(formatText(m), discordMaxContent)
	payload := struct {
		Content string `json:"content"`
	}{Content: content}
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("discord marshal payload: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.WebhookURL, bytes.NewReader(body))
	if err != nil {
		return d.safeError("discord build request", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return d.safeError("discord send", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippetBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		snippet := redactSecret(strings.TrimSpace(string(snippetBytes)), d.WebhookURL)
		if snippet != "" {
			return fmt.Errorf("discord webhook returned status %d: %s", resp.StatusCode, snippet)
		}
		return fmt.Errorf("discord webhook returned status %d", resp.StatusCode)
	}

	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	return nil
}

// safeError unwraps *url.Error so the webhook URL (the secret) is never
// formatted into the message, and redacts any remaining occurrence.
func (d *Discord) safeError(prefix string, err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		err = urlErr.Err
	}
	return redactError(fmt.Errorf("%s: %w", prefix, err), d.WebhookURL)
}

// truncateRunes caps s at n runes, never splitting a multi-byte rune.
func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}
