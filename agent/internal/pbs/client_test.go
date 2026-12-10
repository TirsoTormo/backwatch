package pbs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/TirsoTormo/backwatch/agent/internal/pbs/fakepbs"
)

// sha256Colon returns the colon-separated hex SHA-256 of raw DER bytes.
func sha256Colon(raw []byte) string {
	sum := sha256.Sum256(raw)
	return colonize(hex.EncodeToString(sum[:]))
}

func TestNormalizeFingerprint(t *testing.T) {
	// A valid 32-byte SHA-256 in three equivalent forms.
	bare := "ab" + strings.Repeat("cd", 31) // 64 hex chars
	want, err := hex.DecodeString(bare)
	if err != nil {
		t.Fatalf("setup: %v", err)
	}

	colonUpper := strings.ToUpper(colonize(bare))

	cases := map[string]string{
		"bare lower":  bare,
		"bare upper":  strings.ToUpper(bare),
		"colon lower": colonize(bare),
		"colon upper": colonUpper,
	}
	for name, fp := range cases {
		t.Run(name, func(t *testing.T) {
			got, err := normalizeFingerprint(fp)
			if err != nil {
				t.Fatalf("normalizeFingerprint(%q): %v", fp, err)
			}
			if !strings.EqualFold(hex.EncodeToString(got), bare) {
				t.Fatalf("got %x, want %s", got, bare)
			}
			if len(got) != len(want) {
				t.Fatalf("length %d, want %d", len(got), len(want))
			}
		})
	}
}

func TestNormalizeFingerprintErrors(t *testing.T) {
	cases := map[string]string{
		"too short": "abcd",
		"not hex":   strings.Repeat("zz", 32),
		"too long":  strings.Repeat("ab", 33),
	}
	for name, fp := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := normalizeFingerprint(fp); err == nil {
				t.Fatalf("expected error for %q", fp)
			}
		})
	}
}

func colonize(bare string) string {
	var parts []string
	for i := 0; i < len(bare); i += 2 {
		parts = append(parts, bare[i:i+2])
	}
	return strings.Join(parts, ":")
}

func TestNewClientValidation(t *testing.T) {
	goodFP := strings.Repeat("ab", 32)
	cases := []struct {
		name                                       string
		baseURL, tokenID, tokenSecret, fingerprint string
	}{
		{"empty baseURL", "", "id", "sec", goodFP},
		{"empty tokenID", "https://x", "", "sec", goodFP},
		{"empty tokenSecret", "https://x", "id", "", goodFP},
		{"empty fingerprint", "https://x", "id", "sec", ""},
		{"bad fingerprint", "https://x", "id", "sec", "nothex"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := NewClient(tc.baseURL, tc.tokenID, tc.tokenSecret, tc.fingerprint); err == nil {
				t.Fatalf("expected error")
			}
		})
	}
}

func TestFingerprintPinningMatch(t *testing.T) {
	srv := fakepbs.New()
	defer srv.Close()

	c, err := NewClient(srv.URL(), "user@pbs!tok", "s3cr3t", srv.Fingerprint())
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	if _, err := c.Datastores(context.Background()); err != nil {
		t.Fatalf("Datastores with correct fingerprint should succeed: %v", err)
	}
}

func TestFingerprintPinningMismatch(t *testing.T) {
	srv := fakepbs.New()
	defer srv.Close()

	// A valid-length but deliberately wrong fingerprint.
	wrong := strings.Repeat("00", 32)
	c, err := NewClient(srv.URL(), "user@pbs!tok", "s3cr3t", wrong)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	_, err = c.Datastores(context.Background())
	if err == nil {
		t.Fatalf("expected a TLS/verification error with a wrong fingerprint")
	}
	if !strings.Contains(err.Error(), "fingerprint") {
		t.Fatalf("error should mention fingerprint, got: %v", err)
	}
}

func TestAuthorizationHeader(t *testing.T) {
	srv := fakepbs.New()
	defer srv.Close()

	c, err := NewClient(srv.URL(), "user@pbs!tok", "s3cr3t", srv.Fingerprint())
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	if _, err := c.Datastores(context.Background()); err != nil {
		t.Fatalf("Datastores: %v", err)
	}
	const want = "PBSAPIToken=user@pbs!tok:s3cr3t"
	if srv.LastAuthHeader != want {
		t.Fatalf("Authorization header = %q, want %q", srv.LastAuthHeader, want)
	}
}

func TestNon2xxError(t *testing.T) {
	srv := fakepbs.New()
	defer srv.Close()

	c, err := NewClient(srv.URL(), "id", "sec", srv.Fingerprint())
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	_, err = c.get(context.Background(), "/boom")
	if err == nil {
		t.Fatalf("expected error from non-2xx route")
	}
	if !strings.Contains(err.Error(), "500") {
		t.Fatalf("error should contain status code, got: %v", err)
	}
	if !strings.Contains(err.Error(), "something went wrong") {
		t.Fatalf("error should contain body snippet, got: %v", err)
	}
}

// TestNon2xxPlainServer exercises the error path against a bare TLS test
// server, independent of fakepbs routing.
func TestNon2xxPlainServer(t *testing.T) {
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "forbidden", http.StatusForbidden)
	}))
	defer ts.Close()

	fp := sha256Colon(ts.Certificate().Raw)
	c, err := NewClient(ts.URL, "id", "sec", fp)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	if _, err := c.get(context.Background(), "/anything"); err == nil {
		t.Fatalf("expected 403 error")
	}
}
