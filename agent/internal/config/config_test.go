package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// writeTemp writes contents to a temp file and returns its path.
func writeTemp(t *testing.T, contents string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "agent.yaml")
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatalf("write temp config: %v", err)
	}
	return path
}

const fullYAML = `
server_url: https://backwatch.example.local
agent_token: file-token
poll_interval: 10m
anonymize_names: true
pbs:
  base_url: https://10.0.0.5:8007
  token_id: monitor@pbs!backwatch
  token_secret: file-secret
  fingerprint: AB:CD:EF:00:11:22
`

func TestLoadFileOnly(t *testing.T) {
	path := writeTemp(t, fullYAML)

	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if got.ServerURL != "https://backwatch.example.local" {
		t.Errorf("ServerURL = %q", got.ServerURL)
	}
	if got.AgentToken.Reveal() != "file-token" {
		t.Errorf("AgentToken = %q", got.AgentToken.Reveal())
	}
	if got.PollInterval != 10*time.Minute {
		t.Errorf("PollInterval = %v, want 10m", got.PollInterval)
	}
	if !got.AnonymizeNames {
		t.Errorf("AnonymizeNames = false, want true")
	}
	if got.PBS.BaseURL != "https://10.0.0.5:8007" {
		t.Errorf("PBS.BaseURL = %q", got.PBS.BaseURL)
	}
	if got.PBS.TokenID != "monitor@pbs!backwatch" {
		t.Errorf("PBS.TokenID = %q", got.PBS.TokenID)
	}
	if got.PBS.TokenSecret.Reveal() != "file-secret" {
		t.Errorf("PBS.TokenSecret = %q", got.PBS.TokenSecret.Reveal())
	}
	if got.PBS.Fingerprint != "AB:CD:EF:00:11:22" {
		t.Errorf("PBS.Fingerprint = %q", got.PBS.Fingerprint)
	}
}

func TestEnvOverridesFile(t *testing.T) {
	path := writeTemp(t, fullYAML)

	t.Setenv("BACKWATCH_AGENT_SERVER_URL", "https://override.example.local")
	t.Setenv("BACKWATCH_AGENT_TOKEN", "env-token")
	t.Setenv("BACKWATCH_AGENT_POLL_INTERVAL", "30s")
	t.Setenv("BACKWATCH_AGENT_ANONYMIZE_NAMES", "false")
	t.Setenv("BACKWATCH_AGENT_PBS_BASE_URL", "https://1.2.3.4:8007")
	t.Setenv("BACKWATCH_AGENT_PBS_TOKEN_ID", "env@pbs!tok")
	t.Setenv("BACKWATCH_AGENT_PBS_SECRET", "env-secret")
	t.Setenv("BACKWATCH_AGENT_PBS_FINGERPRINT", "FF:EE:DD")

	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if got.ServerURL != "https://override.example.local" {
		t.Errorf("ServerURL = %q, want env value", got.ServerURL)
	}
	if got.AgentToken.Reveal() != "env-token" {
		t.Errorf("AgentToken = %q, want env value", got.AgentToken.Reveal())
	}
	if got.PollInterval != 30*time.Second {
		t.Errorf("PollInterval = %v, want 30s", got.PollInterval)
	}
	if got.AnonymizeNames {
		t.Errorf("AnonymizeNames = true, want env false")
	}
	if got.PBS.BaseURL != "https://1.2.3.4:8007" {
		t.Errorf("PBS.BaseURL = %q, want env value", got.PBS.BaseURL)
	}
	if got.PBS.TokenID != "env@pbs!tok" {
		t.Errorf("PBS.TokenID = %q, want env value", got.PBS.TokenID)
	}
	if got.PBS.TokenSecret.Reveal() != "env-secret" {
		t.Errorf("PBS.TokenSecret = %q, want env value", got.PBS.TokenSecret.Reveal())
	}
	if got.PBS.Fingerprint != "FF:EE:DD" {
		t.Errorf("PBS.Fingerprint = %q, want env value", got.PBS.Fingerprint)
	}
}

func TestEnvOnlyNonexistentPath(t *testing.T) {
	t.Setenv("BACKWATCH_AGENT_SERVER_URL", "https://only.example.local")
	t.Setenv("BACKWATCH_AGENT_TOKEN", "t")
	t.Setenv("BACKWATCH_AGENT_PBS_BASE_URL", "https://5.6.7.8:8007")
	t.Setenv("BACKWATCH_AGENT_PBS_TOKEN_ID", "u@pbs!t")
	t.Setenv("BACKWATCH_AGENT_PBS_SECRET", "s")
	t.Setenv("BACKWATCH_AGENT_PBS_FINGERPRINT", "AA:BB")

	got, err := Load("/no/such/file/agent.yaml")
	if err != nil {
		t.Fatalf("Load with nonexistent path: %v", err)
	}
	if got.ServerURL != "https://only.example.local" {
		t.Errorf("ServerURL = %q", got.ServerURL)
	}
	if got.PollInterval != 5*time.Minute {
		t.Errorf("PollInterval = %v, want default 5m", got.PollInterval)
	}
}

func TestLoadEmptyPath(t *testing.T) {
	t.Setenv("BACKWATCH_AGENT_SERVER_URL", "https://e.example.local")
	t.Setenv("BACKWATCH_AGENT_TOKEN", "t")
	t.Setenv("BACKWATCH_AGENT_PBS_BASE_URL", "https://5.6.7.8:8007")
	t.Setenv("BACKWATCH_AGENT_PBS_TOKEN_ID", "u@pbs!t")
	t.Setenv("BACKWATCH_AGENT_PBS_SECRET", "s")
	t.Setenv("BACKWATCH_AGENT_PBS_FINGERPRINT", "AA:BB")

	if _, err := Load(""); err != nil {
		t.Fatalf("Load empty path: %v", err)
	}
}

func TestUnreadableBadYAML(t *testing.T) {
	path := writeTemp(t, "server_url: [not a string\n  broken: :::")
	if _, err := Load(path); err == nil {
		t.Fatal("expected error for malformed YAML, got nil")
	}
}

func TestMissingRequiredFields(t *testing.T) {
	// Env-only with nothing set: every required field is missing.
	_, err := Load("")
	if err == nil {
		t.Fatal("expected error for missing required fields, got nil")
	}
	msg := err.Error()
	for _, field := range []string{
		"server_url",
		"pbs.base_url",
		"pbs.token_id",
		"pbs.token_secret",
		"pbs.fingerprint",
	} {
		if !strings.Contains(msg, field) {
			t.Errorf("error message %q does not name missing field %q", msg, field)
		}
	}
}

func TestInvalidPollIntervalEnv(t *testing.T) {
	t.Setenv("BACKWATCH_AGENT_POLL_INTERVAL", "not-a-duration")
	_, err := Load("")
	if err == nil {
		t.Fatal("expected error for invalid poll interval, got nil")
	}
	if !strings.Contains(err.Error(), "BACKWATCH_AGENT_POLL_INTERVAL") {
		t.Errorf("error %q should name the offending env var", err.Error())
	}
}

func TestNegativePollIntervalEnv(t *testing.T) {
	path := writeTemp(t, fullYAML)
	t.Setenv("BACKWATCH_AGENT_POLL_INTERVAL", "-5m")
	_, err := Load(path)
	if err == nil {
		t.Fatal("expected error for negative poll interval, got nil")
	}
	if !strings.Contains(err.Error(), "poll_interval must be positive") {
		t.Errorf("error %q should explain poll_interval must be positive", err.Error())
	}
}

// TestGoStringDoesNotLeakSecrets guards the %#v hole: fmt's GoStringer path must
// not reveal raw secret values, for a value, a pointer, and a Config inside a
// slice. A regression here would print tokens into logs.
func TestGoStringDoesNotLeakSecrets(t *testing.T) {
	c := Config{
		ServerURL:    "https://s.example.local",
		AgentToken:   "super-secret-token",
		PollInterval: 5 * time.Minute,
		PBS: PBSConfig{
			BaseURL:     "https://5.6.7.8:8007",
			TokenID:     "u@pbs!t",
			TokenSecret: "super-secret-pbs",
			Fingerprint: "AA:BB",
		},
	}

	rendered := []string{
		fmt.Sprintf("%#v", c),
		fmt.Sprintf("%#v", &c),
		fmt.Sprintf("%#v", []Config{c}),
	}
	for _, s := range rendered {
		if strings.Contains(s, "super-secret-token") {
			t.Errorf("%%#v leaks AgentToken: %q", s)
		}
		if strings.Contains(s, "super-secret-pbs") {
			t.Errorf("%%#v leaks PBS.TokenSecret: %q", s)
		}
		if !strings.Contains(s, "***") {
			t.Errorf("%%#v missing *** redaction marker: %q", s)
		}
	}
}

// TestSecretUnmarshalsFromYAML confirms a plain YAML string scalar unmarshals
// into the secret-typed fields (yaml.v3 handles this because secret's underlying
// type is string).
func TestSecretUnmarshalsFromYAML(t *testing.T) {
	got, err := Load(writeTemp(t, fullYAML))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.AgentToken.Reveal() != "file-token" {
		t.Errorf("AgentToken did not unmarshal, got %q", got.AgentToken.Reveal())
	}
	if got.PBS.TokenSecret.Reveal() != "file-secret" {
		t.Errorf("PBS.TokenSecret did not unmarshal, got %q", got.PBS.TokenSecret.Reveal())
	}
}

func TestInvalidAnonymizeBoolEnv(t *testing.T) {
	t.Setenv("BACKWATCH_AGENT_ANONYMIZE_NAMES", "maybe")
	_, err := Load("")
	if err == nil {
		t.Fatal("expected error for invalid bool, got nil")
	}
	if !strings.Contains(err.Error(), "BACKWATCH_AGENT_ANONYMIZE_NAMES") {
		t.Errorf("error %q should name the offending env var", err.Error())
	}
}

func TestDefaultPollInterval(t *testing.T) {
	path := writeTemp(t, `
server_url: https://d.example.local
agent_token: t
pbs:
  base_url: https://5.6.7.8:8007
  token_id: u@pbs!t
  token_secret: s
  fingerprint: AA:BB
`)
	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.PollInterval != 5*time.Minute {
		t.Errorf("PollInterval = %v, want default 5m", got.PollInterval)
	}
}

func TestRedaction(t *testing.T) {
	c := Config{
		ServerURL:    "https://s.example.local",
		AgentToken:   "super-secret-token",
		PollInterval: 5 * time.Minute,
		PBS: PBSConfig{
			BaseURL:     "https://5.6.7.8:8007",
			TokenID:     "u@pbs!t",
			TokenSecret: "super-secret-pbs",
			Fingerprint: "AA:BB",
		},
	}

	for _, s := range []string{c.String(), c.Redacted()} {
		if strings.Contains(s, "super-secret-token") {
			t.Errorf("rendered config leaks AgentToken: %q", s)
		}
		if strings.Contains(s, "super-secret-pbs") {
			t.Errorf("rendered config leaks PBS.TokenSecret: %q", s)
		}
		if !strings.Contains(s, "***") {
			t.Errorf("rendered config missing *** redaction marker: %q", s)
		}
		// Non-secret fields should still be visible.
		if !strings.Contains(s, "https://s.example.local") {
			t.Errorf("rendered config dropped ServerURL: %q", s)
		}
	}
}

func TestRedactionEmptySecretsShownEmpty(t *testing.T) {
	c := Config{ServerURL: "https://s", PollInterval: time.Minute}
	s := c.String()
	if strings.Contains(s, "***") {
		t.Errorf("empty secrets should not render as ***, got %q", s)
	}
}
