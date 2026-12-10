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

const defaultResendEndpoint = "https://api.resend.com/emails"

// Resend sends email notifications through the Resend HTTP API — an alternative
// email transport to SMTP. The API key is sent as a Bearer credential and never
// appears in returned errors.
type Resend struct {
	APIKey   string
	From     string
	To       []string
	Client   *http.Client
	endpoint string
}

// NewResend constructs a Resend notifier. A nil client gets a default
// 10-second-timeout client.
func NewResend(apiKey, from string, to []string, client *http.Client) *Resend {
	if client == nil {
		client = &http.Client{Timeout: defaultNotifyTimeout}
	}
	return &Resend{
		APIKey:   apiKey,
		From:     from,
		To:       to,
		Client:   client,
		endpoint: defaultResendEndpoint,
	}
}

// Name returns the notifier identifier "resend".
func (r *Resend) Name() string { return "resend" }

// Notify sends m as an email via the Resend API. The subject carries the title
// (with severity prefix), the text body carries Message.Body. Returned errors
// never contain the API key.
func (r *Resend) Notify(ctx context.Context, m Message) error {
	if r.APIKey == "" {
		return errors.New("resend: missing API key")
	}
	if strings.TrimSpace(r.From) == "" {
		return errors.New("resend: missing from address")
	}
	if len(r.To) == 0 {
		return errors.New("resend: missing to address")
	}

	endpoint := r.endpoint
	if endpoint == "" {
		endpoint = defaultResendEndpoint
	}
	client := r.Client
	if client == nil {
		client = &http.Client{Timeout: defaultNotifyTimeout}
	}

	payload := struct {
		From    string   `json:"from"`
		To      []string `json:"to"`
		Subject string   `json:"subject"`
		Text    string   `json:"text"`
	}{
		From:    r.From,
		To:      r.To,
		Subject: formatTitle(m),
		Text:    m.Body,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("resend marshal payload: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return r.safeError("resend build request", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+r.APIKey)

	resp, err := client.Do(req)
	if err != nil {
		return r.safeError("resend send", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippetBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		snippet := redactSecret(strings.TrimSpace(string(snippetBytes)), r.APIKey)
		if snippet != "" {
			return fmt.Errorf("resend API returned status %d: %s", resp.StatusCode, snippet)
		}
		return fmt.Errorf("resend API returned status %d", resp.StatusCode)
	}

	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	return nil
}

func (r *Resend) safeError(prefix string, err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		err = urlErr.Err
	}
	return redactError(fmt.Errorf("%s: %w", prefix, err), r.APIKey)
}
