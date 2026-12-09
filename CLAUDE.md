# CLAUDE.md — Backwatch working notes

Context and conventions for anyone (human or agent) working on this repo.
Read this before writing code.

## What Backwatch is

A self-hosted, open-source monitor for Proxmox Backup Server (PBS). PBS warns
when a backup *fails*, but not when a backup *never arrives* (revoked token,
offline client, a machine nobody scheduled). Backwatch watches every backup
group and alerts on: late/failed backups, failed PBS tasks, missing or failed
verification, and datastores about to fill. It also flags anomalies (a snapshot
~50% smaller than usual, or a mass snapshot deletion) and sends a weekly summary.

Audience: homelabbers and small IT shops managing one or more PBS instances.
Everything user-facing is in **English** (r/Proxmox, r/homelab, r/selfhosted).

## Architecture

PBS usually sits behind a home router, unreachable from outside. So:

- **agent** (in-network): reads the PBS API read-only, every 5 minutes builds a
  metadata-only report and POSTs it over **outbound HTTPS** to the server.
- **server**: stores reports (SQLite), runs the rule engine, sends alerts,
  serves an htmx dashboard.
- Self-hosted: agent + server ship in one `docker compose`. A future paid cloud
  reuses the same agent pointed at a remote server — do not design anything that
  prevents that.

## Core rule: detecting a missing backup

- **Cadence** of a group = median of the intervals between its last 10 snapshots.
- **Age** = time since the newest snapshot (use PBS timestamps, not local clock).
- `age < 1.25 * cadence + margin` → **OK**
- `age < 2 * cadence` → **LATE**
- otherwise → **FAILED**
- A manually pinned schedule overrides the learned cadence.
- PBS **namespaces** must be respected throughout.

## Closed decisions (do not change without asking the owner)

- Agent: Go, single static binary for amd64 and arm64; must run fine on a Raspberry Pi.
- Server: Go + SQLite (PostgreSQL arrives with the cloud; avoid SQLite-only SQL where easy).
- Dashboard: server-rendered HTML + htmx. No heavy frontend frameworks, no JS build step.
- Licenses: agent MIT, server AGPL-3.0, shared code MIT.
- PBS TLS: support self-signed certs by **pinning the fingerprint**, never by disabling TLS verification.
- PBS token: read-only, role DatastoreAudit as the baseline; the agent can never delete or change anything.
- Agent makes outbound connections only; never ask users to open router ports.
- Only metadata leaves the agent (dates, sizes, states); never backup contents.
- Agent poll cadence: every 5 minutes.
- Branding (below).

## Open decisions (resolved pragmatically; see DECISIONS.md)

SQLite driver (pure-Go, no CGO), config format (YAML), logging (slog), HTTP
router (stdlib), migrations (embedded SQL). Each is marked "(proposal)" and may
be revisited.

## Branding (hard rule)

"Proxmox" must not appear in the product name, repo name, binaries, or Docker
images. Describe it as "for Proxmox Backup Server". README must carry:

> Proxmox® is a registered trademark of Proxmox Server Solutions GmbH.
> Backwatch is not affiliated with Proxmox.

Do not use their logo.

## Security is the selling point, not an extra

- TLS to PBS with pinned fingerprint; no default "insecure skip verify".
- Secrets never in logs or in the repo. Only `*.example` configs are committed.
- Optional anonymization of VM/group names before sending (stable hash).
- Metadata only — a test must fail if a report could carry paths or contents.
- Dashboard never served without a password.

## Repo layout

```
agent/    MIT    — agent binary. May import shared/ and stdlib ONLY. Never server/.
server/   AGPL   — server + htmx dashboard. May import shared/.
shared/   MIT    — report schema and shared types. No agent/server-specific logic.
deploy/          — docker-compose.yml, Dockerfiles, *.example configs.
docs/            — spec (PROMPT.md), verified PBS API notes, DECISIONS pointer.
```

Single Go module (see DECISIONS.md). Import rule above keeps the agent MIT-clean.

## Working rules for coding agents

1. Plan before coding each milestone.
2. Small commits, clear English messages (`feat:`, `fix:`, `test:`, `docs:`, `chore:`).
3. `go build ./...`, `go vet ./...`, `go test ./...` must pass after every change.
   Do not report something done without running it.
4. Few dependencies; justify each in one line (in DECISIONS.md).
5. **Never invent PBS API routes or fields.** Verify in the PBS api-viewer and
   against the lab PBS. What you cannot verify, mark `// TODO(verify): ...` and
   flag it to the owner at the milestone close.
6. Don't change a closed decision without asking.
7. Work in milestones (Hitos). At the end of each: stop, say what you did, how
   the owner tests it, and what's still open.

## Milestones

- **Hito 0** — scaffolding (this): repo layout, licenses, CLAUDE.md, DECISIONS.md,
  README skeleton, minimal CI. No feature code.
- **Hito 1** — agent reads PBS (TLS fingerprint pinning, namespaces), computes
  cadence/age, emits report v1. Fake PBS + table tests.
- **Hito 2** — server receives authenticated reports, stores in SQLite
  (incl. last_report_at per agent), runs the rule engine, serves password-gated htmx dashboard.
- **Hito 3** — alert engine (state transitions, reminders, recovery, "can't read
  PBS"), Telegram + email channels, weekly summary.
- **Hito 4** — packaging: docker compose, <5min README, amd64/arm64 binaries,
  GitHub Actions publishing to GHCR. Run the 6-failure lab checklist.

## Build cheatsheet

```
go build ./...
go vet ./...
go test ./...
go run ./agent/cmd/backwatch-agent version
go run ./server/cmd/backwatch-server version
```
