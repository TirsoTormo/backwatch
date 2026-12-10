<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/brand/png/backwatch-logo-mono-white.png">
    <img alt="Backwatch" src="docs/brand/png/backwatch-logo-primary.png" width="440">
  </picture>
</p>

<p align="center"><strong>Monitoring for Proxmox Backup Server that tells you when a backup <em>never arrives</em>.</strong></p>

[![CI](https://github.com/TirsoTormo/backwatch/actions/workflows/ci.yml/badge.svg)](https://github.com/TirsoTormo/backwatch/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](agent/LICENSE)
[![License: AGPL v3](https://img.shields.io/badge/License-AGPL_v3-blue.svg)](server/LICENSE)

PBS warns you when a backup fails. It stays silent when a backup simply never
runs — a revoked token, an offline client, a machine nobody scheduled. Backwatch
watches every backup group and alerts you when a backup is **late**, **failed**,
**unverified**, or when a **datastore is about to fill**. It also catches
anomalies (a snapshot suddenly 50% smaller, a mass snapshot deletion) and sends a
weekly all-clear summary.

> **Status:** alpha — usable in a lab. Not production-hardened yet.

## Why

- A backup that "passes" is not the same as a backup that arrives.
- PBS notifies you when a backup fails. It says nothing when one never runs.
- Silence hides the real risks: a revoked token, an offline client, a machine
  nobody scheduled.
- Backwatch learns each group's rhythm and speaks up only when something is wrong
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

## Quick start (< 5 minutes)

**Prerequisites:** Docker with the Compose plugin.

```bash
# 1. Grab the compose file and example env
curl -LO https://github.com/TirsoTormo/backwatch/releases/latest/download/docker-compose.yml
curl -L -o .env https://github.com/TirsoTormo/backwatch/releases/latest/download/env.example
```

Edit `.env` and set three values:

```
BACKWATCH_SERVER_ADMIN_PASSWORD=<strong password>
BACKWATCH_AGENT_TOKEN=<random secret shared by server and agent>
BACKWATCH_AGENT_PBS_SECRET=<your PBS token secret>
```

```bash
# 2. Start
docker compose up -d

# 3. Open the dashboard
open http://localhost:8080
```

Log in with the password you set. Backwatch will start watching your PBS instance
within the first 5-minute poll.

By default the agent reads PBS connection details from `BACKWATCH_AGENT_*`
environment variables.

> **PBS self-signed certificate?** Copy `deploy/agent.yaml.example` to
> `agent.yaml` and set `pbs.fingerprint` to your PBS certificate's SHA-256
> fingerprint. Then uncomment the volumes line in `docker-compose.yml` so the
> agent can mount the file.

## Configuration

| Variable | Required | Description |
|---|---|---|
| `BACKWATCH_SERVER_ADMIN_PASSWORD` | yes | Dashboard password |
| `BACKWATCH_AGENT_TOKEN` | yes | Shared secret between agent and server |
| `BACKWATCH_AGENT_PBS_SECRET` | yes | PBS API token secret |
| `BACKWATCH_VERSION` | no | Image tag to pin (default: `latest`) |
| `BACKWATCH_SERVER_TELEGRAM_TOKEN` | no | Telegram bot token for alerts |
| `BACKWATCH_SERVER_SMTP_PASSWORD` | no | SMTP password for email alerts |
| `BACKWATCH_SERVER_NTFY_TOKEN` | no | ntfy Bearer token (protected topics) |
| `BACKWATCH_SERVER_DISCORD_WEBHOOK_URL` | no | Discord webhook URL for alerts |
| `BACKWATCH_SERVER_WEBHOOK_AUTH` | no | Authorization header for the generic webhook |
| `BACKWATCH_SERVER_RESEND_API_KEY` | no | Resend API key for email alerts |

Full options are in `deploy/agent.yaml.example` and `deploy/server.yaml.example`.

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
