// Package sender POSTs a metadata-only report.Report to the backwatch server
// over outbound HTTPS.
//
// This package is licensed MIT (see agent/LICENSE); it imports only the stdlib
// and the shared report wire types. It must never import server/ code.
//
// The agent token authenticates the POST via a Bearer header. It is never
// logged and never placed in an error: Send's errors carry only the HTTP status
// and a bounded, server-provided body snippet.
package sender

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/TirsoTormo/backwatch/shared/report"
)

// sendTimeout bounds a single POST, including connect and body read. The server
// lives on the public internet behind a reverse proxy, so this absorbs a slow
// link without letting a wedged connection stall the poll loop.
const sendTimeout = 30 * time.Second

// reportsPath is the server route the agent POSTs reports to.
const reportsPath = "/api/v1/reports"

// Send marshals r as JSON and POSTs it to serverURL + reportsPath, carrying the
// agent token as a Bearer credential. It returns nil only on a 2xx response.
//
// ctx governs the request; Send also applies its own client timeout so a
// context without a deadline cannot hang forever. A non-2xx status yields an
// error with the status code and a short snippet of the response body (never
// the token). The response body is always drained and closed.
func Send(ctx context.Context, serverURL, agentToken string, r report.Report) error {
	body, err := json.Marshal(r)
	if err != nil {
		return fmt.Errorf("sender: marshal report: %w", err)
	}

	url := strings.TrimRight(serverURL, "/") + reportsPath
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("sender: build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+agentToken)
	req.Header.Set("Content-Type", "application/json")

	client := &http.Client{Timeout: sendTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("sender: POST %s: %w", url, err)
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("sender: POST %s: unexpected status %d: %s", url, resp.StatusCode, snippet(respBody))
	}
	return nil
}

// snippet returns a short, single-line form of a response body for errors.
func snippet(body []byte) string {
	const max = 200
	s := strings.TrimSpace(string(bytes.ReplaceAll(body, []byte("\n"), []byte(" "))))
	if len(s) > max {
		s = s[:max] + "..."
	}
	if s == "" {
		return "(empty body)"
	}
	return s
}
