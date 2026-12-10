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

> **Status:** alpha — usable in a lab. Not production-hardened yet.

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

## Quick start (< 5 minutes)

**Prerequisites:** Docker with the Compose plugin.

```bash
# 1. Grab the compose file and example env
curl -LO https://github.com/TirsoTormo/backwatch/releases/latest/download/docker-compose.yml
curl -LO https://github.com/TirsoTormo/backwatch/releases/latest/download/.env.example
cp .env.example .env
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

**Agent configuration** — by default the agent reads PBS connection details from
`BACKWATCH_AGENT_*` environment variables. For TLS fingerprint pinning (required
for self-signed PBS certs), mount a config file:

```bash
cp deploy/agent.yaml.example agent.yaml   # edit PBS base_url, token_id, fingerprint
# then uncomment the volumes block in docker-compose.yml
docker compose up -d agent
```

See `deploy/agent.yaml.example` and `deploy/server.yaml.example` for all options.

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
