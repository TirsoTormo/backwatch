<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/brand/png/backwatch-logo-mono-white.png">
    <img alt="Backwatch" src="docs/brand/png/backwatch-logo-primary.png" width="440">
  </picture>
</p>

<p align="center"><strong>Monitoring for Proxmox Backup Server that tells you when a backup <em>never arrives</em>.</strong></p>

PBS warns you when a backup fails. It stays silent when a backup simply never
runs — a revoked token, an offline client, a machine nobody scheduled. Backwatch
watches every backup group and alerts you when a backup is **late**, **failed**,
**unverified**, or when a **datastore is about to fill**. It also catches
anomalies (a snapshot suddenly 50% smaller, a mass snapshot deletion) and sends a
weekly all-clear summary.

> **Status:** early development (Hito 0 — scaffolding). Not usable yet.

## Why

- A missing backup is invisible in PBS until you need the backup.
- PBS's native notifications are easy to misconfigure ("only on failure" that
  still emails every success).
- Backwatch learns each group's rhythm and only speaks up when something is wrong
  — never one email per successful backup.

## How it works

PBS usually sits behind your home router, unreachable from outside. So Backwatch
splits in two:

- An **agent** inside your network reads the PBS API **read-only** and, every
  5 minutes, pushes a **metadata-only** summary over **outbound HTTPS** to the
  server. No inbound ports to open.
- A **server** stores the data, applies the rules, sends alerts, and serves a
  small web dashboard.

Both ship together in one `docker compose` for self-hosting.

## Security by design

- **Read-only PBS token** (role `DatastoreAudit`): the agent cannot delete or
  change anything.
- **Outbound only**: no router ports to open.
- **Metadata only**: dates, sizes, and states leave your network — never backup
  contents.
- **Pinned TLS fingerprint** for PBS self-signed certs — verification is never
  disabled.
- **Optional anonymization** of VM/group names before they are sent.

## Alerts

Email (SMTP or Resend), Telegram, ntfy, Discord, and webhook. You get a message
when a group changes state and when it recovers — plus a configurable reminder
while something stays broken. If the agent can't read PBS at all, that is itself
an alert, never silence.

## Install (coming in Hito 4)

A `docker compose up -d` quick start (under 5 minutes) will land here once the
first release is ready.

## License

This is a monorepo with per-component licenses:

- `agent/` and `shared/` — **MIT** (see `agent/LICENSE`, `shared/LICENSE`)
- `server/` — **AGPL-3.0** (see `server/LICENSE`)

The agent stays MIT-clean by depending only on `shared/` (MIT) and the Go
standard library.

## Roadmap (not in v1)

Detecting Proxmox VE VMs with no backup (v1.1), restic and Borg (v1.2), restore
testing, multi-user teams, status pages, and the paid cloud.

---

Proxmox® is a registered trademark of Proxmox Server Solutions GmbH. Backwatch is
not affiliated with Proxmox.
