// Package pbs is a read-only client for the Proxmox Backup Server API.
//
// This package is licensed MIT (see agent/LICENSE); it imports only the stdlib
// and must never import server/ code.
//
// PBS ships a self-signed certificate, so the client pins the server's leaf
// certificate by SHA-256 fingerprint instead of trusting a CA. It NEVER
// disables TLS verification: InsecureSkipVerify is set only so that a custom
// VerifyConnection callback can take over and enforce the pinned fingerprint,
// failing the handshake on any mismatch. See NewClient.
//
// Routes and response field names here are hints, not a confirmed contract;
// see docs/pbs-api-notes.md. Fields that could not be confirmed without a real
// PBS are marked with TODO(verify) at their parse site in api.go.
package pbs

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// requestTimeout bounds a single PBS request. PBS sits on a LAN, so 30s is
// generous; it exists to keep a wedged connection from hanging the agent.
const requestTimeout = 30 * time.Second

// Client is a read-only PBS API client with a pinned TLS fingerprint.
type Client struct {
	httpClient  *http.Client
	baseURL     string
	tokenID     string
	tokenSecret string
}

// NewClient builds a Client that reaches PBS at baseURL, authenticates with the
// given API token, and pins the server's leaf certificate to fingerprint.
//
// fingerprint is a SHA-256 of the leaf certificate's DER bytes, accepted as
// colon-separated hex ("AB:CD:..") or bare hex, case-insensitive. It must
// decode to exactly 32 bytes.
//
// The returned client fails the TLS handshake (and therefore every request) if
// the server presents a leaf certificate whose SHA-256 does not match.
func NewClient(baseURL, tokenID, tokenSecret, fingerprint string) (*Client, error) {
	switch {
	case baseURL == "":
		return nil, fmt.Errorf("pbs: baseURL is empty")
	case tokenID == "":
		return nil, fmt.Errorf("pbs: tokenID is empty")
	case tokenSecret == "":
		return nil, fmt.Errorf("pbs: tokenSecret is empty")
	case fingerprint == "":
		return nil, fmt.Errorf("pbs: fingerprint is empty")
	}

	want, err := normalizeFingerprint(fingerprint)
	if err != nil {
		return nil, err
	}

	transport := &http.Transport{
		TLSClientConfig: &tls.Config{
			// InsecureSkipVerify disables the default CA/hostname checks ONLY
			// so VerifyConnection below can enforce the pinned fingerprint. The
			// handshake still fails on any mismatch; verification is not
			// skipped, it is replaced with fingerprint pinning.
			InsecureSkipVerify: true, //nolint:gosec // pinned via VerifyConnection
			VerifyConnection: func(cs tls.ConnectionState) error {
				if len(cs.PeerCertificates) == 0 {
					return fmt.Errorf("pbs: server presented no certificate")
				}
				got := sha256.Sum256(cs.PeerCertificates[0].Raw)
				if subtle.ConstantTimeCompare(got[:], want) != 1 {
					return fmt.Errorf(
						"pbs: certificate fingerprint mismatch: got %s, want %s",
						hex.EncodeToString(got[:]),
						hex.EncodeToString(want),
					)
				}
				return nil
			},
		},
	}

	return &Client{
		httpClient:  &http.Client{Transport: transport, Timeout: requestTimeout},
		baseURL:     strings.TrimRight(baseURL, "/"),
		tokenID:     tokenID,
		tokenSecret: tokenSecret,
	}, nil
}

// normalizeFingerprint parses a SHA-256 fingerprint given as colon-separated or
// bare hex (case-insensitive) into its 32 raw bytes.
func normalizeFingerprint(fp string) ([]byte, error) {
	clean := strings.ReplaceAll(fp, ":", "")
	clean = strings.ReplaceAll(clean, " ", "")
	clean = strings.ToLower(clean)

	raw, err := hex.DecodeString(clean)
	if err != nil {
		return nil, fmt.Errorf("pbs: fingerprint is not valid hex: %w", err)
	}
	if len(raw) != sha256.Size {
		return nil, fmt.Errorf(
			"pbs: fingerprint must be %d bytes (SHA-256), got %d",
			sha256.Size, len(raw),
		)
	}
	return raw, nil
}

// get performs a GET against c.baseURL + "/api2/json" + apiPath and returns the
// raw value of the response's "data" field.
//
// apiPath must begin with "/" and may include a query string. On a non-2xx
// status it returns an error carrying the status code and a short body snippet.
func (c *Client) get(ctx context.Context, apiPath string) (json.RawMessage, error) {
	url := c.baseURL + "/api2/json" + apiPath

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("pbs: build request for %s: %w", apiPath, err)
	}
	// PBS API-token auth. The secret is never logged.
	req.Header.Set("Authorization", "PBSAPIToken="+c.tokenID+":"+c.tokenSecret)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("pbs: request %s: %w", apiPath, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("pbs: read response %s: %w", apiPath, err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf(
			"pbs: GET %s: unexpected status %d: %s",
			apiPath, resp.StatusCode, snippet(body),
		)
	}

	// PBS wraps every payload as {"data": ...}; return the raw data value.
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, fmt.Errorf("pbs: decode envelope for %s: %w", apiPath, err)
	}
	return envelope.Data, nil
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
