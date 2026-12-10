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
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Defaults used when neither the file nor the environment sets a value.
const (
	defaultListen         = ":8080"
	defaultDBPath         = "/data/backwatch.db"
	defaultReminderEvery  = 6 * time.Hour
	defaultTickEvery      = 60 * time.Second
	defaultSummaryWeekday = "monday"
	defaultSummaryHour    = 9
)

// Duration wraps time.Duration so it can be unmarshalled from a YAML string
// such as "6h" or "90s". An empty string leaves it zero (callers apply a
// default).
type Duration struct{ time.Duration }

// UnmarshalYAML parses a duration string ("6h", "60s", "500ms") into d.
func (d *Duration) UnmarshalYAML(value *yaml.Node) error {
	var s string
	if err := value.Decode(&s); err != nil {
		return err
	}
	if s == "" {
		return nil
	}
	parsed, err := time.ParseDuration(s)
	if err != nil {
		return fmt.Errorf("invalid duration %q: %w", s, err)
	}
	d.Duration = parsed
	return nil
}

// NotifierConfig describes one alert channel. Type selects which fields matter.
// Secret-typed fields (Token, SMTPPassword, WebhookURL, AuthHeader, APIKey)
// self-redact when logged.
type NotifierConfig struct {
	Type string `yaml:"type"` // telegram | email | ntfy | discord | webhook | resend

	// telegram (also: ntfy Bearer token)
	Token  secret `yaml:"token"`
	ChatID string `yaml:"chat_id"`

	// email (also reused by resend for From/To)
	SMTPHost     string   `yaml:"smtp_host"`
	SMTPPort     int      `yaml:"smtp_port"`
	SMTPUsername string   `yaml:"smtp_username"`
	SMTPPassword secret   `yaml:"smtp_password"`
	From         string   `yaml:"from"`
	To           []string `yaml:"to"`

	// ntfy
	NtfyServer string `yaml:"ntfy_server"` // default https://ntfy.sh
	NtfyTopic  string `yaml:"ntfy_topic"`

	// discord — the whole webhook URL embeds a token, so it is secret
	WebhookURL secret `yaml:"webhook_url"`

	// webhook (generic) — URL is not secret; AuthHeader is
	URL        string `yaml:"url"`
	AuthHeader secret `yaml:"auth_header"`

	// resend
	APIKey secret `yaml:"api_key"`
}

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

	// Alerting (Hito 3). All optional: with no notifiers the server still runs
	// and serves the dashboard, it just sends nothing.
	Notifiers        []NotifierConfig `yaml:"notifiers"`
	ReminderInterval Duration         `yaml:"reminder_interval"` // default 6h
	TickInterval     Duration         `yaml:"tick_interval"`     // default 60s
	SummaryWeekday   string           `yaml:"summary_weekday"`   // default "monday"
	SummaryHour      int              `yaml:"summary_hour"`      // default 9 (local)
}

// Environment variable names. Env values override file values.
const (
	envListen        = "BACKWATCH_SERVER_LISTEN"
	envDBPath        = "BACKWATCH_SERVER_DB_PATH"
	envAdminPassword = "BACKWATCH_SERVER_ADMIN_PASSWORD"
	envTelegramToken = "BACKWATCH_SERVER_TELEGRAM_TOKEN"
	envSMTPPassword  = "BACKWATCH_SERVER_SMTP_PASSWORD"
	envNtfyToken     = "BACKWATCH_SERVER_NTFY_TOKEN"
	envDiscordURL    = "BACKWATCH_SERVER_DISCORD_WEBHOOK_URL"
	envWebhookAuth   = "BACKWATCH_SERVER_WEBHOOK_AUTH"
	envResendAPIKey  = "BACKWATCH_SERVER_RESEND_API_KEY"
)

// Weekday returns the configured summary weekday (default Monday). Unknown
// names fall back to Monday.
func (c Config) Weekday() time.Weekday {
	switch strings.ToLower(strings.TrimSpace(c.SummaryWeekday)) {
	case "sunday":
		return time.Sunday
	case "tuesday":
		return time.Tuesday
	case "wednesday":
		return time.Wednesday
	case "thursday":
		return time.Thursday
	case "friday":
		return time.Friday
	case "saturday":
		return time.Saturday
	default:
		return time.Monday
	}
}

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
	if c.ReminderInterval.Duration == 0 {
		c.ReminderInterval.Duration = defaultReminderEvery
	}
	if c.TickInterval.Duration == 0 {
		c.TickInterval.Duration = defaultTickEvery
	}
	if c.SummaryWeekday == "" {
		c.SummaryWeekday = defaultSummaryWeekday
	}
	if c.SummaryHour == 0 {
		c.SummaryHour = defaultSummaryHour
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
	// Secret overrides apply to the first notifier of each type, so tokens and
	// SMTP passwords can be supplied by the environment instead of the file.
	if v, ok := os.LookupEnv(envTelegramToken); ok {
		for i := range c.Notifiers {
			if c.Notifiers[i].Type == "telegram" {
				c.Notifiers[i].Token = secret(v)
				break
			}
		}
	}
	if v, ok := os.LookupEnv(envSMTPPassword); ok {
		for i := range c.Notifiers {
			if c.Notifiers[i].Type == "email" {
				c.Notifiers[i].SMTPPassword = secret(v)
				break
			}
		}
	}
	if v, ok := os.LookupEnv(envNtfyToken); ok {
		for i := range c.Notifiers {
			if c.Notifiers[i].Type == "ntfy" {
				c.Notifiers[i].Token = secret(v)
				break
			}
		}
	}
	if v, ok := os.LookupEnv(envDiscordURL); ok {
		for i := range c.Notifiers {
			if c.Notifiers[i].Type == "discord" {
				c.Notifiers[i].WebhookURL = secret(v)
				break
			}
		}
	}
	if v, ok := os.LookupEnv(envWebhookAuth); ok {
		for i := range c.Notifiers {
			if c.Notifiers[i].Type == "webhook" {
				c.Notifiers[i].AuthHeader = secret(v)
				break
			}
		}
	}
	if v, ok := os.LookupEnv(envResendAPIKey); ok {
		for i := range c.Notifiers {
			if c.Notifiers[i].Type == "resend" {
				c.Notifiers[i].APIKey = secret(v)
				break
			}
		}
	}
}

// validate reports required fields that are empty. The dashboard must never be
// served without a password, so an empty AdminPassword is a hard error.
func (c Config) validate() error {
	if c.AdminPassword == "" {
		return fmt.Errorf("admin_password is required")
	}
	for i, n := range c.Notifiers {
		switch n.Type {
		case "telegram":
			if n.Token == "" || n.ChatID == "" {
				return fmt.Errorf("notifier %d (telegram): token and chat_id are required", i)
			}
		case "email":
			if n.SMTPHost == "" || n.From == "" || len(n.To) == 0 {
				return fmt.Errorf("notifier %d (email): smtp_host, from, and at least one to are required", i)
			}
		case "ntfy":
			if n.NtfyTopic == "" {
				return fmt.Errorf("notifier %d (ntfy): ntfy_topic is required", i)
			}
		case "discord":
			if n.WebhookURL == "" {
				return fmt.Errorf("notifier %d (discord): webhook_url is required", i)
			}
		case "webhook":
			if n.URL == "" {
				return fmt.Errorf("notifier %d (webhook): url is required", i)
			}
		case "resend":
			if n.APIKey == "" || n.From == "" || len(n.To) == 0 {
				return fmt.Errorf("notifier %d (resend): api_key, from, and at least one to are required", i)
			}
		case "":
			return fmt.Errorf("notifier %d: type is required", i)
		default:
			return fmt.Errorf("notifier %d: unknown type %q", i, n.Type)
		}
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
	types := make([]string, len(c.Notifiers))
	for i, n := range c.Notifiers {
		types[i] = n.Type
	}
	return fmt.Sprintf(
		"Config{Listen:%q DBPath:%q AdminPassword:%q Notifiers:[%s] ReminderInterval:%s TickInterval:%s Summary:%s@%02d:00}",
		c.Listen,
		c.DBPath,
		c.AdminPassword,
		strings.Join(types, " "),
		c.ReminderInterval.Duration,
		c.TickInterval.Duration,
		c.SummaryWeekday,
		c.SummaryHour,
	)
}
