package config

import (
	"strings"
	"testing"
	"time"
)

func TestLoad_Notifiers(t *testing.T) {
	path := writeConfig(t, `
admin_password: "secret"
reminder_interval: "2h"
tick_interval: "30s"
summary_weekday: "friday"
summary_hour: 8
notifiers:
  - type: telegram
    token: "file-token"
    chat_id: "12345"
  - type: email
    smtp_host: smtp.example.com
    smtp_port: 587
    smtp_username: bot@example.com
    smtp_password: "file-pass"
    from: bot@example.com
    to: ["ops@example.com", "me@example.com"]
`)
	c, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(c.Notifiers) != 2 {
		t.Fatalf("Notifiers = %d, want 2", len(c.Notifiers))
	}
	if c.ReminderInterval.Duration != 2*time.Hour {
		t.Errorf("ReminderInterval = %s, want 2h", c.ReminderInterval.Duration)
	}
	if c.TickInterval.Duration != 30*time.Second {
		t.Errorf("TickInterval = %s, want 30s", c.TickInterval.Duration)
	}
	if c.Weekday() != time.Friday {
		t.Errorf("Weekday = %s, want Friday", c.Weekday())
	}
	if c.SummaryHour != 8 {
		t.Errorf("SummaryHour = %d, want 8", c.SummaryHour)
	}
	tg := c.Notifiers[0]
	if tg.Type != "telegram" || tg.Token.Reveal() != "file-token" || tg.ChatID != "12345" {
		t.Errorf("telegram notifier wrong: %+v", tg)
	}
	em := c.Notifiers[1]
	if em.Type != "email" || em.SMTPPort != 587 || len(em.To) != 2 || em.SMTPPassword.Reveal() != "file-pass" {
		t.Errorf("email notifier wrong: %+v", em)
	}
}

func TestLoad_DefaultAlertingValues(t *testing.T) {
	path := writeConfig(t, "admin_password: \"secret\"\n")
	c, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.ReminderInterval.Duration != 6*time.Hour {
		t.Errorf("ReminderInterval default = %s, want 6h", c.ReminderInterval.Duration)
	}
	if c.TickInterval.Duration != 60*time.Second {
		t.Errorf("TickInterval default = %s, want 60s", c.TickInterval.Duration)
	}
	if c.Weekday() != time.Monday || c.SummaryHour != 9 {
		t.Errorf("summary default = %s@%d, want Monday@9", c.Weekday(), c.SummaryHour)
	}
	if len(c.Notifiers) != 0 {
		t.Errorf("Notifiers default = %d, want 0", len(c.Notifiers))
	}
}

func TestLoad_EnvOverridesNotifierSecrets(t *testing.T) {
	path := writeConfig(t, `
admin_password: "secret"
notifiers:
  - type: telegram
    token: "file-token"
    chat_id: "12345"
  - type: email
    smtp_host: smtp.example.com
    smtp_password: "file-pass"
    from: bot@example.com
    to: ["ops@example.com"]
`)
	t.Setenv(envTelegramToken, "env-token")
	t.Setenv(envSMTPPassword, "env-pass")

	c, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.Notifiers[0].Token.Reveal() != "env-token" {
		t.Errorf("telegram token = %q, want env-token", c.Notifiers[0].Token.Reveal())
	}
	if c.Notifiers[1].SMTPPassword.Reveal() != "env-pass" {
		t.Errorf("smtp password = %q, want env-pass", c.Notifiers[1].SMTPPassword.Reveal())
	}
}

func TestLoad_NotifierValidation(t *testing.T) {
	cases := map[string]string{
		"telegram_missing_chat": "admin_password: \"s\"\nnotifiers:\n  - type: telegram\n    token: \"t\"\n",
		"email_missing_to":      "admin_password: \"s\"\nnotifiers:\n  - type: email\n    smtp_host: h\n    from: a@b.c\n",
		"unknown_type":          "admin_password: \"s\"\nnotifiers:\n  - type: carrierpigeon\n",
		"missing_type":          "admin_password: \"s\"\nnotifiers:\n  - token: \"t\"\n",
		"bad_duration":          "admin_password: \"s\"\nreminder_interval: \"6 fortnights\"\n",
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Load(writeConfig(t, body)); err == nil {
				t.Fatalf("expected error for %s, got nil", name)
			}
		})
	}
}

func TestRedaction_NotifierSecrets(t *testing.T) {
	path := writeConfig(t, `
admin_password: "topsecret"
notifiers:
  - type: telegram
    token: "tok-should-not-leak"
    chat_id: "12345"
  - type: email
    smtp_host: smtp.example.com
    smtp_password: "pw-should-not-leak"
    from: a@b.c
    to: ["x@y.z"]
`)
	c, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	red := c.Redacted()
	for _, leak := range []string{"topsecret", "tok-should-not-leak", "pw-should-not-leak"} {
		if strings.Contains(red, leak) {
			t.Errorf("Redacted leaked %q: %s", leak, red)
		}
	}
	if !strings.Contains(red, "telegram") || !strings.Contains(red, "email") {
		t.Errorf("Redacted should list notifier types: %s", red)
	}
}
