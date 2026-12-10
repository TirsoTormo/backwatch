# Security Policy

Backwatch handles credentials to backup infrastructure, so we take security
seriously. Thank you for helping keep it and its users safe.

## Reporting a vulnerability

**Please do not report security vulnerabilities through public GitHub issues,
discussions, or pull requests.**

Report privately through one of:

- **GitHub Security Advisories** — the preferred channel. Go to the repository's
  **Security → Advisories → Report a vulnerability** to open a private report.
- **Email** — <tirso.tormoo@gmail.com> with the details below.

Please include, as far as you can:

- A description of the vulnerability and its impact.
- Steps to reproduce (a proof of concept if possible).
- Affected version(s) or commit, and your environment.
- Any suggested remediation.

You can expect an acknowledgement within a few days. We will keep you informed of
progress and coordinate a disclosure timeline with you. Please give us a
reasonable window to release a fix before any public disclosure.

## Supported versions

Backwatch is pre-1.0. Security fixes target the latest release and `main`. Older
tagged releases are not patched.

| Version | Supported |
|---|---|
| latest release / `main` | ✅ |
| older tags | ❌ |

## Scope and hardening notes

Backwatch is designed to minimise its own attack surface:

- The agent uses a **read-only** PBS token (`DatastoreAudit`) and makes
  **outbound** connections only.
- Only **metadata** (dates, sizes, states) leaves the agent — never backup contents.
- TLS to PBS is verified via a **pinned fingerprint**; it is never disabled.
- Secrets are read from the environment or config and are **redacted** from logs
  and error messages. Only `*.example` configs are committed.
- The dashboard refuses to start without an admin password.

If you find a case where any of the above does not hold, that is a security bug —
please report it as above.
