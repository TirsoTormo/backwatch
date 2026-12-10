package config

import (
	"strings"
	"testing"
)

func TestLoad_NewChannels(t *testing.T) {
	path := writeConfig(t, `
admin_password: "secret"
notifiers:
  - type: ntfy
    ntfy_server: https://ntfy.example.com
    ntfy_topic: backups
    token: "ntfy-file-token"
  - type: discord
    webhook_url: "https://discord.com/api/webhooks/1/file-secret"
  - type: webhook
    url: https://hooks.example.com/in
    auth_header: "Bearer file-auth"
  - type: resend
    api_key: "re_file_key"
    from: backwatch@example.com
    to: ["ops@example.com"]
`)
	c, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(c.Notifiers) != 4 {
		t.Fatalf("Notifiers = %d, want 4", len(c.Notifiers))
	}
	nt := c.Notifiers[0]
	if nt.Type != "ntfy" || nt.NtfyServer != "https://ntfy.example.com" || nt.NtfyTopic != "backups" || nt.Token.Reveal() != "ntfy-file-token" {
		t.Errorf("ntfy notifier wrong: %+v", nt)
	}
	if c.Notifiers[1].WebhookURL.Reveal() != "https://discord.com/api/webhooks/1/file-secret" {
		t.Errorf("discord webhook_url wrong: %+v", c.Notifiers[1])
	}
	wh := c.Notifiers[2]
	if wh.URL != "https://hooks.example.com/in" || wh.AuthHeader.Reveal() != "Bearer file-auth" {
		t.Errorf("webhook notifier wrong: %+v", wh)
	}
	rs := c.Notifiers[3]
	if rs.APIKey.Reveal() != "re_file_key" || rs.From != "backwatch@example.com" || len(rs.To) != 1 {
		t.Errorf("resend notifier wrong: %+v", rs)
	}
}

func TestLoad_NewChannelsEnvOverrides(t *testing.T) {
	path := writeConfig(t, `
admin_password: "secret"
notifiers:
  - type: ntfy
    ntfy_topic: t
  - type: discord
    webhook_url: "file-url"
  - type: webhook
    url: https://h/in
  - type: resend
    api_key: "file-key"
    from: a@b.c
    to: ["x@y.z"]
`)
	t.Setenv(envNtfyToken, "env-ntfy-token")
	t.Setenv(envDiscordURL, "https://discord.com/api/webhooks/env")
	t.Setenv(envWebhookAuth, "Bearer env-auth")
	t.Setenv(envResendAPIKey, "re_env_key")

	c, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.Notifiers[0].Token.Reveal() != "env-ntfy-token" {
		t.Errorf("ntfy token = %q, want env override", c.Notifiers[0].Token.Reveal())
	}
	if c.Notifiers[1].WebhookURL.Reveal() != "https://discord.com/api/webhooks/env" {
		t.Errorf("discord url = %q, want env override", c.Notifiers[1].WebhookURL.Reveal())
	}
	if c.Notifiers[2].AuthHeader.Reveal() != "Bearer env-auth" {
		t.Errorf("webhook auth = %q, want env override", c.Notifiers[2].AuthHeader.Reveal())
	}
	if c.Notifiers[3].APIKey.Reveal() != "re_env_key" {
		t.Errorf("resend key = %q, want env override", c.Notifiers[3].APIKey.Reveal())
	}
}

func TestLoad_NewChannelValidation(t *testing.T) {
	cases := map[string]string{
		"ntfy_missing_topic":  "admin_password: \"s\"\nnotifiers:\n  - type: ntfy\n",
		"discord_missing_url": "admin_password: \"s\"\nnotifiers:\n  - type: discord\n",
		"webhook_missing_url": "admin_password: \"s\"\nnotifiers:\n  - type: webhook\n",
		"resend_missing_key":  "admin_password: \"s\"\nnotifiers:\n  - type: resend\n    from: a@b.c\n    to: [\"x@y.z\"]\n",
		"resend_missing_to":   "admin_password: \"s\"\nnotifiers:\n  - type: resend\n    api_key: k\n    from: a@b.c\n",
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Load(writeConfig(t, body)); err == nil {
				t.Fatalf("expected error for %s, got nil", name)
			}
		})
	}
}

func TestRedaction_NewChannelSecrets(t *testing.T) {
	path := writeConfig(t, `
admin_password: "topsecret"
notifiers:
  - type: discord
    webhook_url: "discord-url-should-not-leak"
  - type: webhook
    url: https://h/in
    auth_header: "auth-should-not-leak"
  - type: resend
    api_key: "key-should-not-leak"
    from: a@b.c
    to: ["x@y.z"]
`)
	c, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	red := c.Redacted()
	for _, leak := range []string{"discord-url-should-not-leak", "auth-should-not-leak", "key-should-not-leak"} {
		if strings.Contains(red, leak) {
			t.Errorf("Redacted leaked %q: %s", leak, red)
		}
	}
}
