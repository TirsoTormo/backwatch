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

const defaultTelegramBaseURL = "https://api.telegram.org"

// Telegram sends notifications via the Telegram Bot API sendMessage endpoint.
type Telegram struct {
	Token   string
	ChatID  string
	Client  *http.Client // defaults to a 10s-timeout client if nil
	baseURL string
}

// NewTelegram constructs a Telegram notifier. If client is nil, a default
// http.Client with a 10-second timeout is used.
func NewTelegram(token, chatID string, client *http.Client) *Telegram {
	if client == nil {
		client = &http.Client{Timeout: defaultNotifyTimeout}
	}
	return &Telegram{
		Token:   token,
		ChatID:  chatID,
		Client:  client,
		baseURL: defaultTelegramBaseURL,
	}
}

// Name returns the notifier identifier "telegram".
func (t *Telegram) Name() string { return "telegram" }

// Notify posts m to the configured Telegram chat using the Bot API.
// Returned errors never contain the bot token.
func (t *Telegram) Notify(ctx context.Context, m Message) error {
	if t.Token == "" {
		return errors.New("telegram: missing bot token")
	}
	if t.ChatID == "" {
		return errors.New("telegram: missing chat ID")
	}

	baseURL := strings.TrimRight(t.baseURL, "/")
	if baseURL == "" {
		baseURL = defaultTelegramBaseURL
	}

	client := t.Client
	if client == nil {
		client = &http.Client{Timeout: defaultNotifyTimeout}
	}

	payload := struct {
		ChatID string `json:"chat_id"`
		Text   string `json:"text"`
	}{
		ChatID: t.ChatID,
		Text:   formatText(m),
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("telegram marshal payload: %w", err)
	}

	endpoint := baseURL + "/bot" + t.Token + "/sendMessage"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return t.safeError("telegram build request", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return t.safeError("telegram send", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippetBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		snippet := redactSecret(strings.TrimSpace(string(snippetBytes)), t.Token)
		if snippet != "" {
			return fmt.Errorf("telegram API returned status %d: %s", resp.StatusCode, snippet)
		}
		return fmt.Errorf("telegram API returned status %d", resp.StatusCode)
	}

	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	return nil
}

// safeError unwraps *url.Error so the request URL (which embeds the bot token)
// is never formatted into the error message, and redacts any remaining occurrence.
func (t *Telegram) safeError(prefix string, err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		err = urlErr.Err
	}
	return redactError(fmt.Errorf("%s: %w", prefix, err), t.Token)
}
