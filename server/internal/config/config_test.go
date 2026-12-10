package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "server.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write temp config: %v", err)
	}
	return path
}

func TestLoad_FileOnly(t *testing.T) {
	path := writeConfig(t, `listen: ":9090"
db_path: "/var/lib/backwatch.db"
admin_password: "filepass"
`)

	c, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.Listen != ":9090" {
		t.Errorf("Listen = %q, want :9090", c.Listen)
	}
	if c.DBPath != "/var/lib/backwatch.db" {
		t.Errorf("DBPath = %q, want /var/lib/backwatch.db", c.DBPath)
	}
	if c.AdminPassword.Reveal() != "filepass" {
		t.Errorf("AdminPassword = %q, want filepass", c.AdminPassword.Reveal())
	}
}

func TestLoad_EnvOverridesFile(t *testing.T) {
	path := writeConfig(t, `listen: ":9090"
db_path: "/var/lib/backwatch.db"
admin_password: "filepass"
`)
	t.Setenv(envListen, ":7070")
	t.Setenv(envDBPath, "/env/path.db")
	t.Setenv(envAdminPassword, "envpass")

	c, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.Listen != ":7070" {
		t.Errorf("Listen = %q, want :7070 (env wins)", c.Listen)
	}
	if c.DBPath != "/env/path.db" {
		t.Errorf("DBPath = %q, want /env/path.db (env wins)", c.DBPath)
	}
	if c.AdminPassword.Reveal() != "envpass" {
		t.Errorf("AdminPassword = %q, want envpass (env wins)", c.AdminPassword.Reveal())
	}
}

func TestLoad_EnvOnlyNonexistentPath(t *testing.T) {
	// A path that does not exist is env-only, not an error.
	path := filepath.Join(t.TempDir(), "does-not-exist.yaml")
	t.Setenv(envListen, ":7070")
	t.Setenv(envDBPath, "/env/path.db")
	t.Setenv(envAdminPassword, "envpass")

	c, err := Load(path)
	if err != nil {
		t.Fatalf("Load with missing file should not error: %v", err)
	}
	if c.Listen != ":7070" || c.DBPath != "/env/path.db" || c.AdminPassword.Reveal() != "envpass" {
		t.Errorf("env-only load wrong: %s", c)
	}
}

func TestLoad_DefaultsApplied(t *testing.T) {
	// Empty path, only the required password set: defaults fill the rest.
	t.Setenv(envAdminPassword, "pw")

	c, err := Load("")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.Listen != defaultListen {
		t.Errorf("Listen = %q, want default %q", c.Listen, defaultListen)
	}
	if c.DBPath != defaultDBPath {
		t.Errorf("DBPath = %q, want default %q", c.DBPath, defaultDBPath)
	}
}

func TestLoad_MissingAdminPassword(t *testing.T) {
	// No file, no env: admin_password is required.
	c, err := Load("")
	if err == nil {
		t.Fatalf("expected error for missing admin_password, got config %s", c)
	}
	if !strings.Contains(err.Error(), "admin_password is required") {
		t.Errorf("error = %q, want it to contain %q", err.Error(), "admin_password is required")
	}
}

func TestLoad_UnparseableFile(t *testing.T) {
	path := writeConfig(t, "listen: \":9090\"\n\tbad: : : indentation\n")
	if _, err := Load(path); err == nil {
		t.Fatalf("expected parse error for malformed YAML")
	}
}

func TestRedaction(t *testing.T) {
	t.Setenv(envAdminPassword, "supersecret")
	c, err := Load("")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	// The raw password must never appear under any fmt verb, including %#v.
	for _, s := range []string{
		fmt.Sprintf("%v", c),
		fmt.Sprintf("%s", c),
		fmt.Sprintf("%#v", c),
		c.String(),
		c.Redacted(),
	} {
		if strings.Contains(s, "supersecret") {
			t.Errorf("password leaked: %q", s)
		}
		if !strings.Contains(s, "***") {
			t.Errorf("expected redacted marker *** in %q", s)
		}
	}

	// Reveal is the explicit escape hatch.
	if c.AdminPassword.Reveal() != "supersecret" {
		t.Errorf("Reveal() = %q, want supersecret", c.AdminPassword.Reveal())
	}
}

func TestRedaction_GoStringDoesNotLeak(t *testing.T) {
	// Direct %#v on the secret field alone (fmt's GoStringer path).
	s := secret("topsecret")
	if got := fmt.Sprintf("%#v", s); strings.Contains(got, "topsecret") {
		t.Errorf("%%#v leaked secret: %q", got)
	}
}
