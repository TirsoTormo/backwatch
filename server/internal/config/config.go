// Package config loads the Backwatch server's configuration from a YAML file,
// applies environment-variable overrides, fills defaults, and validates it.
//
// This package is licensed AGPL-3.0 (see server/LICENSE). It imports only the
// stdlib and gopkg.in/yaml.v3; it must never import agent/ code — the agent's
// config package is deliberately not reused so the layering stays clean.
//
// Secret handling: Config carries one secret (AdminPassword) of the unexported
// secret type, which redacts itself under every fmt verb — %v, %s, and %#v — so
// neither logging a Config nor dumping it with %#v can leak the raw value.
// Config also has String/Redacted methods for a tidy single-line view. Callers
// that genuinely need the plaintext must call Reveal.
package config

import (
	"errors"
	"fmt"
	"os"

	"gopkg.in/yaml.v3"
)

// Defaults used when neither the file nor the environment sets a value.
const (
	defaultListen = ":8080"
	defaultDBPath = "/data/backwatch.db"
)

// secret is a string that never reveals itself when printed. Its String and
// GoString methods both redact, so a secret-typed field renders as "***" (or ""
// when empty) under every fmt verb, including %v, %s, and %#v. This closes the
// hole where %#v (fmt's GoStringer path) would otherwise bypass Config.String
// and dump the raw bytes. Callers that need the plaintext must ask via Reveal.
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
// plaintext; it is named so call sites that need the real password stand out.
func (s secret) Reveal() string { return string(s) }

// Config is the server's full runtime configuration. YAML tags match the keys
// in deploy/server.yaml.example. AdminPassword is of type secret, so it
// self-redacts under every fmt verb (%v, %s, and %#v); use Reveal to read it.
type Config struct {
	Listen        string `yaml:"listen"`
	DBPath        string `yaml:"db_path"`
	AdminPassword secret `yaml:"admin_password"` // secret
}

// Environment variable names. Env values override file values.
const (
	envListen        = "BACKWATCH_SERVER_LISTEN"
	envDBPath        = "BACKWATCH_SERVER_DB_PATH"
	envAdminPassword = "BACKWATCH_SERVER_ADMIN_PASSWORD"
)

// Load reads configuration from the YAML file at path (if given and present),
// overlays environment overrides, fills defaults, and validates.
//
// If path is empty or the file does not exist, Load starts from a zero Config
// and runs env-only — that is not an error, so the server can be configured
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

	applyEnv(&c)

	if c.Listen == "" {
		c.Listen = defaultListen
	}
	if c.DBPath == "" {
		c.DBPath = defaultDBPath
	}

	if err := c.validate(); err != nil {
		return Config{}, err
	}

	return c, nil
}

// applyEnv overlays environment overrides onto c. Only variables that are set
// (os.LookupEnv) override; an unset variable leaves the file value intact.
func applyEnv(c *Config) {
	if v, ok := os.LookupEnv(envListen); ok {
		c.Listen = v
	}
	if v, ok := os.LookupEnv(envDBPath); ok {
		c.DBPath = v
	}
	if v, ok := os.LookupEnv(envAdminPassword); ok {
		c.AdminPassword = secret(v)
	}
}

// validate reports required fields that are empty. The dashboard must never be
// served without a password, so an empty AdminPassword is a hard error.
func (c Config) validate() error {
	if c.AdminPassword == "" {
		return fmt.Errorf("admin_password is required")
	}
	return nil
}

// String renders the config with the secret redacted. Because it exists, fmt's
// %v and %s verbs use it, so logging a Config never leaks AdminPassword.
func (c Config) String() string {
	return c.Redacted()
}

// Redacted returns a human-readable, single-line view of the config with
// AdminPassword replaced by "***" (empty stays empty). The secret field
// self-redacts via its String method, so %s prints the safe form. This is the
// only intended way to print a Config.
func (c Config) Redacted() string {
	return fmt.Sprintf(
		"Config{Listen:%q DBPath:%q AdminPassword:%q}",
		c.Listen,
		c.DBPath,
		c.AdminPassword,
	)
}
