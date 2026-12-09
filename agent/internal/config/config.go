// Package config loads the Backwatch agent's configuration from a YAML file,
// applies environment-variable overrides, fills defaults, and validates it.
//
// This package is licensed MIT (see agent/LICENSE). It imports only the stdlib
// and gopkg.in/yaml.v3; it must never import server/ code.
//
// Secret handling: Config carries two secrets (AgentToken and PBS.TokenSecret).
// Both are of the unexported secret type, which redacts itself under every fmt
// verb — %v, %s, and %#v — so neither logging a Config nor dumping it with %#v
// can leak a raw value. Config also has String/Redacted methods for a tidy
// single-line view. The approach is "safe by default": you must call Reveal on a
// secret field to obtain the plaintext, you cannot print it by accident.
package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// defaultPollInterval is the closed-decision agent cadence: read PBS and report
// every 5 minutes. Used when neither the file nor the environment sets one.
const defaultPollInterval = 5 * time.Minute

// secret is a string that never reveals itself when printed. Its String and
// GoString methods both redact, so a secret-typed field renders as "***" (or ""
// when empty) under every fmt verb, including %v, %s, and %#v. This closes the
// hole where %#v (fmt's GoStringer path) would otherwise bypass Config.String
// and dump the raw bytes. Callers that genuinely need the plaintext must ask for
// it explicitly via Reveal.
type secret string

// String redacts: "***" for a non-empty secret, "" for an empty one, so an unset
// secret is visibly unset rather than looking configured.
func (s secret) String() string {
	if s == "" {
		return ""
	}
	return "***"
}

// GoString makes %#v redact too. Without it, %#v on a secret (or on a struct
// that contains one) would print the raw underlying string.
func (s secret) GoString() string {
	if s == "" {
		return `""`
	}
	return "***"
}

// Reveal returns the raw secret value. This is the only way to obtain the
// plaintext; it is named so call sites that need the real token stand out.
func (s secret) Reveal() string { return string(s) }

// Config is the agent's full runtime configuration. YAML tags match the keys in
// deploy/agent.yaml.example. The two secret fields are of type secret, so they
// self-redact under every fmt verb (%v, %s, and %#v); use Reveal to read them.
type Config struct {
	ServerURL      string        `yaml:"server_url"`
	AgentToken     secret        `yaml:"agent_token"` // secret
	PollInterval   time.Duration `yaml:"poll_interval"`
	AnonymizeNames bool          `yaml:"anonymize_names"`
	PBS            PBSConfig     `yaml:"pbs"`
}

// PBSConfig is how the agent reaches the Proxmox Backup Server, read-only. TLS
// is pinned via Fingerprint; verification is never disabled.
type PBSConfig struct {
	BaseURL     string `yaml:"base_url"`
	TokenID     string `yaml:"token_id"`
	TokenSecret secret `yaml:"token_secret"` // secret
	Fingerprint string `yaml:"fingerprint"`
}

// Environment variable names. Env values override file values.
const (
	envServerURL      = "BACKWATCH_AGENT_SERVER_URL"
	envAgentToken     = "BACKWATCH_AGENT_TOKEN"
	envPollInterval   = "BACKWATCH_AGENT_POLL_INTERVAL"
	envAnonymizeNames = "BACKWATCH_AGENT_ANONYMIZE_NAMES"
	envPBSBaseURL     = "BACKWATCH_AGENT_PBS_BASE_URL"
	envPBSTokenID     = "BACKWATCH_AGENT_PBS_TOKEN_ID"
	envPBSSecret      = "BACKWATCH_AGENT_PBS_SECRET"
	envPBSFingerprint = "BACKWATCH_AGENT_PBS_FINGERPRINT"
)

// Load reads configuration from the YAML file at path (if given and present),
// overlays environment overrides, fills defaults, and validates.
//
// If path is empty or the file does not exist, Load starts from a zero Config
// and runs env-only — that is not an error, so the agent can be configured
// entirely through the environment. If path names a file that exists but cannot
// be read or parsed, Load returns an error.
func Load(path string) (Config, error) {
	var c Config

	if path != "" {
		data, err := os.ReadFile(path)
		switch {
		case err == nil:
			if err := yaml.Unmarshal(data, &c); err != nil {
				return Config{}, fmt.Errorf("parse config file %q: %w", path, err)
			}
		case errors.Is(err, os.ErrNotExist):
			// Missing file: fall through to env-only mode.
		default:
			return Config{}, fmt.Errorf("read config file %q: %w", path, err)
		}
	}

	if err := applyEnv(&c); err != nil {
		return Config{}, err
	}

	if c.PollInterval == 0 {
		c.PollInterval = defaultPollInterval
	}

	if err := c.validate(); err != nil {
		return Config{}, err
	}

	return c, nil
}

// applyEnv overlays environment overrides onto c. Only variables that are set
// (os.LookupEnv) override; an unset variable leaves the file value intact. A
// malformed duration or bool returns a clear error naming the variable.
func applyEnv(c *Config) error {
	if v, ok := os.LookupEnv(envServerURL); ok {
		c.ServerURL = v
	}
	if v, ok := os.LookupEnv(envAgentToken); ok {
		c.AgentToken = secret(v)
	}
	if v, ok := os.LookupEnv(envPollInterval); ok {
		d, err := time.ParseDuration(v)
		if err != nil {
			return fmt.Errorf("%s=%q: invalid duration: %w", envPollInterval, v, err)
		}
		c.PollInterval = d
	}
	if v, ok := os.LookupEnv(envAnonymizeNames); ok {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return fmt.Errorf("%s=%q: invalid boolean: %w", envAnonymizeNames, v, err)
		}
		c.AnonymizeNames = b
	}
	if v, ok := os.LookupEnv(envPBSBaseURL); ok {
		c.PBS.BaseURL = v
	}
	if v, ok := os.LookupEnv(envPBSTokenID); ok {
		c.PBS.TokenID = v
	}
	if v, ok := os.LookupEnv(envPBSSecret); ok {
		c.PBS.TokenSecret = secret(v)
	}
	if v, ok := os.LookupEnv(envPBSFingerprint); ok {
		c.PBS.Fingerprint = v
	}
	return nil
}

// validate reports every required field that is empty in a single error, so the
// operator can fix them all at once rather than one per run.
func (c Config) validate() error {
	var missing []string
	if c.ServerURL == "" {
		missing = append(missing, "server_url")
	}
	if c.PBS.BaseURL == "" {
		missing = append(missing, "pbs.base_url")
	}
	if c.PBS.TokenID == "" {
		missing = append(missing, "pbs.token_id")
	}
	if c.PBS.TokenSecret == "" {
		missing = append(missing, "pbs.token_secret")
	}
	if c.PBS.Fingerprint == "" {
		missing = append(missing, "pbs.fingerprint")
	}
	if len(missing) > 0 {
		return fmt.Errorf("missing required config fields: %s", strings.Join(missing, ", "))
	}
	if c.PollInterval <= 0 {
		return fmt.Errorf("poll_interval must be positive, got %s", c.PollInterval)
	}
	return nil
}

// String renders the config with secrets redacted. Because it exists, fmt's %v
// and %s verbs use it, so logging a Config never leaks AgentToken or
// PBS.TokenSecret. Empty secrets render as empty, not as "***".
func (c Config) String() string {
	return c.Redacted()
}

// Redacted returns a human-readable, single-line view of the config with the two
// secrets replaced by "***" (empty secrets stay empty). The secret fields
// self-redact via their String method, so %s prints the safe form. This is the
// only intended way to print a Config.
func (c Config) Redacted() string {
	return fmt.Sprintf(
		"Config{ServerURL:%q AgentToken:%q PollInterval:%s AnonymizeNames:%t "+
			"PBS:{BaseURL:%q TokenID:%q TokenSecret:%q Fingerprint:%q}}",
		c.ServerURL,
		c.AgentToken,
		c.PollInterval,
		c.AnonymizeNames,
		c.PBS.BaseURL,
		c.PBS.TokenID,
		c.PBS.TokenSecret,
		c.PBS.Fingerprint,
	)
}
