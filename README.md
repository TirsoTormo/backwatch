<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/brand/png/backwatch-logo-mono-white.png">
    <img alt="Backwatch" src="docs/brand/png/backwatch-logo-primary.png" width="440">
  </picture>
</p>

<p align="center"><strong>Backwatch tells you when a backup on Proxmox Backup Server never arrived.</strong></p>

<p align="center">
  <a href="https://github.com/TirsoTormo/backwatch/actions/workflows/ci.yml"><img alt="CI" src="https://github.com/TirsoTormo/backwatch/actions/workflows/ci.yml/badge.svg"></a>
  <a href="https://github.com/TirsoTormo/backwatch/releases/latest"><img alt="Release" src="https://img.shields.io/github/v/release/TirsoTormo/backwatch?sort=semver"></a>
  <a href="agent/LICENSE"><img alt="Agent: MIT" src="https://img.shields.io/badge/agent-MIT-blue.svg"></a>
  <a href="server/LICENSE"><img alt="Server: AGPL v3" src="https://img.shields.io/badge/server-AGPL--3.0-blue.svg"></a>
</p>

> **Status:** alpha — usable in a lab. Real-PBS verification is in progress (see [Roadmap](#roadmap)).

## See it

When a group goes quiet, you get a message like this — not silence:

```
🔴 Backwatch ALERT
tank [prod] vm/101 backup failed/missing
Last snapshot 2d 7h ago (expected roughly every 24h).
```

And when it recovers:

```
🟢 Backwatch RECOVERED
tank [prod] vm/101 is backing up again (last snapshot 12m ago).
```

<!-- TODO: replace with a GIF of a real Telegram alert + the dashboard. -->

## The problem

Proxmox Backup Server tells you when a backup **job fails**. It stays silent when
a backup simply **never runs** — a revoked token, an offline client, a VM nobody
ever scheduled. By the time you notice, the restore you needed isn't there.
Backwatch learns each backup group's rhythm and speaks up the moment one goes missing.

## Features

- **Missing-backup detection** — learns each group's cadence and reports **OK / LATE / FAILED**.
- **Failed PBS tasks** — surfaces backup tasks that ended in error.
- **Verification** — flags snapshots that failed verification or haven't been verified in N days.
- **Disk** — per-datastore usage and a **server-side projected fill date**.
- **Anomalies** — a snapshot suddenly ~50% smaller, or a mass snapshot deletion.
- **Alerts** — Email (SMTP or Resend), Telegram, ntfy, Discord, and generic webhook.
- **Weekly summary** — a digest like `All OK: 23 groups, 161 snapshots verified`.
- **Namespaces** — respected throughout.
- 🚧 **Agent-down alerting** — the server already records each agent's last report; the alert itself is planned.
- 🚧 **Proxmox VE VMs with no backup** (v1.1), **restic & Borg** (v1.2).

## Requirements

- **Docker** with the Compose plugin (self-hosted stack runs agent + server together).
- **Proxmox Backup Server** reachable from inside your network. Developed against PBS 3.x.
- A PBS **read-only API token** (see [Configuration](#configuration)).
- The agent is a single static binary for **linux/amd64** and **linux/arm64** — it runs fine on a Raspberry Pi.

## Quick start (< 5 minutes)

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

Log in with the password you set. Backwatch starts watching within the first 5-minute poll.

> **PBS self-signed certificate?** Copy `deploy/agent.yaml.example` to `agent.yaml`
> and set `pbs.fingerprint` to your PBS certificate's SHA-256 fingerprint. Then
> uncomment the volumes line in `docker-compose.yml` so the agent can mount the file.

## Configuration

### Create the PBS API token (minimum permissions)

Backwatch only ever **reads** PBS. Give it the least privilege it needs:

1. In the PBS UI: **Configuration → Access Control → API Tokens → Add**. Create a
   token such as `monitor@pbs!backwatch` and copy the secret (shown once).
2. Under **Permissions → Add**, grant the token the **`DatastoreAudit`** role on
   path `/` (read-only). This lets it list datastores, groups, snapshots, and
   verification state without any ability to change or delete anything.
3. For a self-signed PBS certificate, pin its SHA-256 fingerprint in `agent.yaml`
   (`pbs.fingerprint`). TLS verification is pinned, never disabled.

> Seeing **tasks of other users** may require a broader audit role on
> `/system/tasks`. Start with `DatastoreAudit`; widen only if needed.

### Environment variables

| Variable | Required | Description |
|---|---|---|
| `BACKWATCH_SERVER_ADMIN_PASSWORD` | yes | Dashboard password (server refuses to start without it) |
| `BACKWATCH_AGENT_TOKEN` | yes | Shared secret the agent uses to authenticate to the server |
| `BACKWATCH_AGENT_PBS_SECRET` | yes | PBS API token secret |
| `BACKWATCH_VERSION` | no | Image tag to pin (default: `latest`) |
| `BACKWATCH_SERVER_TELEGRAM_TOKEN` | no | Telegram bot token |
| `BACKWATCH_SERVER_SMTP_PASSWORD` | no | SMTP password for email alerts |
| `BACKWATCH_SERVER_NTFY_TOKEN` | no | ntfy Bearer token (protected topics) |
| `BACKWATCH_SERVER_DISCORD_WEBHOOK_URL` | no | Discord webhook URL |
| `BACKWATCH_SERVER_WEBHOOK_AUTH` | no | Authorization header for the generic webhook |
| `BACKWATCH_SERVER_RESEND_API_KEY` | no | Resend API key for email alerts |

Full options (PBS connection, alert channels, thresholds, schedules) are
documented inline in [`deploy/agent.yaml.example`](deploy/agent.yaml.example) and
[`deploy/server.yaml.example`](deploy/server.yaml.example).

## Usage

**"How many hours without a backup is too many?"** — you don't set a fixed number.
Backwatch learns it: the cadence of a group is the median interval between its
last 10 snapshots. A group is **OK** while its age stays near that cadence,
**LATE** past ~1.25× it, and **FAILED** past 2×. Backups that run daily, hourly,
or weekly each get their own baseline automatically.

**Where alerts go** — configure one or more channels in `server.yaml` (or via the
env vars above). You get a message when a group changes state and again when it
recovers, plus a configurable reminder while something stays broken. If the agent
can't read PBS at all, that itself is an alert — never silence.

**Tuning** — reminder cadence, the weekly-summary day/time, and the evaluation
tick are all set in `server.yaml`; see the example file.

## How it works

PBS usually sits behind a home router, unreachable from outside. So Backwatch
splits in two and only ever makes **outbound** connections:

```mermaid
flowchart LR
    PBS[("Proxmox Backup Server<br/>(read-only API)")]
    Agent["backwatch-agent<br/>(in your network)"]
    Server["backwatch-server<br/>SQLite · rules · dashboard"]
    Notify["Alerts<br/>Email · Telegram · ntfy · Discord · webhook"]
    Dash["htmx dashboard"]

    PBS -->|"reads metadata<br/>every 5 min"| Agent
    Agent -->|"outbound HTTPS<br/>metadata only"| Server
    Server --> Notify
    Server --> Dash
```

- The **agent** reads the PBS API read-only, builds a metadata-only report every
  5 minutes, and POSTs it over outbound HTTPS. No inbound ports to open.
- The **server** stores reports in SQLite, runs the rule engine, sends alerts, and
  serves a small htmx dashboard.

## Security

Backwatch handles credentials to your backup infrastructure, so security is a
first-class concern, not an add-on:

- **Read-only** PBS token (role `DatastoreAudit`) — the agent cannot change or delete anything.
- **Outbound only** — no router ports to open.
- **Metadata only** — dates, sizes, and states leave your network; never backup contents.
- **Pinned TLS fingerprint** for self-signed PBS certs — verification is never disabled.
- **Optional anonymization** of VM/group names before they are sent.

Found a vulnerability? Please report it privately — see [SECURITY.md](SECURITY.md).
Do not open a public issue for security problems.

## Roadmap

- **v1.0** — real-PBS verification of every API field/route, the 6-failure lab checklist, production hardening.
- **v1.1** — detect Proxmox VE VMs that have no backup at all.
- **v1.2** — restic and Borg repositories alongside PBS.
- **Later** — restore testing, multi-user teams, status pages, and an optional hosted cloud.

Track progress in the [issues](https://github.com/TirsoTormo/backwatch/issues).

## Contributing

Contributions are welcome. Fork → feature branch → PR against `main`, with
[Conventional Commits](https://www.conventionalcommits.org/) and green
`go build/vet/test`. Start with a [`good first issue`](https://github.com/TirsoTormo/backwatch/labels/good%20first%20issue).
See [CONTRIBUTING.md](CONTRIBUTING.md) for the dev setup and full workflow, and
[CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md) for community expectations.

## License

Monorepo with per-component licenses:

- `agent/` and `shared/` — **MIT** (see [`agent/LICENSE`](agent/LICENSE), [`shared/LICENSE`](shared/LICENSE))
- `server/` — **AGPL-3.0** (see [`server/LICENSE`](server/LICENSE))

The agent stays MIT-clean by depending only on `shared/` (MIT) and the Go standard library.

## Credits

Built by [Tirso Tormo](https://github.com/TirsoTormo). Changelog in [CHANGELOG.md](CHANGELOG.md).

---

Proxmox® is a registered trademark of Proxmox Server Solutions GmbH. Backwatch is
not affiliated with Proxmox.
