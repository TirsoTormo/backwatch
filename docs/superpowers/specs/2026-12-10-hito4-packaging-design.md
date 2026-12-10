# Hito 4 — Packaging & Release Design

**Date:** 2026-12-10  
**Status:** approved → implementation

## Scope

Package Backwatch for self-hosted deployment:
- Multi-stage Dockerfiles for agent and server
- GitHub Actions `release.yml` — GHCR multi-arch images + binary artifacts on `v*` tags
- `deploy/.env.example` — template for required environment variables
- `README.md` — <5min quickstart (docker compose path only)
- `docs/lab-checklist.md` — 6-failure lab checklist

Existing: `deploy/docker-compose.yml` (skeleton), `deploy/*.yaml.example`, `.github/workflows/ci.yml` (cross-compile matrix already there, no publish yet).

## Image paths

Go module: `github.com/TirsoTormo/backwatch` → GHCR owner lowercase:
- `ghcr.io/tirstotormo/backwatch-agent:<tag>`
- `ghcr.io/tirstotormo/backwatch-server:<tag>`

## Dockerfiles

Two files: `deploy/Dockerfile.agent`, `deploy/Dockerfile.server`.

Multi-stage pattern:
```
FROM golang:1.27-alpine AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/binary ./path/cmd/name

FROM scratch
COPY --from=builder /out/binary /binary
ENTRYPOINT ["/binary"]
```

Server needs `/data` volume mount point (SQLite). Agent has no persistent state.

## docker-compose updates

Replace placeholder image refs with real GHCR paths. Add `image:` tag variable `${BACKWATCH_VERSION:-latest}` so users can pin.

## .env.example

```
BACKWATCH_SERVER_ADMIN_PASSWORD=change-me
BACKWATCH_AGENT_TOKEN=change-me
BACKWATCH_AGENT_PBS_SECRET=change-me
BACKWATCH_VERSION=latest
```

## GitHub Actions release.yml

Triggered on `push: tags: ['v*']`.

**Job 1 — docker:** `docker/setup-buildx-action` → `docker/login-action` (GHCR) → `docker/build-push-action` with `platforms: linux/amd64,linux/arm64`. One job builds both images (agent + server) using matrix or two steps.

**Job 2 — binaries:** Cross-compile agent + server for `linux/amd64` and `linux/arm64` (CGO_ENABLED=0). Upload 4 artifacts as GitHub release assets via `softprops/action-gh-release`.

Secrets needed: `GITHUB_TOKEN` (auto-provided) is enough for both GHCR and release assets.

## README.md structure

1. One-paragraph description
2. Prerequisites: Docker + docker compose plugin
3. Quick start (3 commands):
   ```
   curl -LO https://github.com/TirsoTormo/backwatch/releases/latest/download/docker-compose.yml
   cp deploy/.env.example .env   # edit passwords
   docker compose up -d
   ```
4. Configuration: point to `deploy/*.yaml.example`
5. Trademark disclaimer (required by CLAUDE.md branding rule)

## 6-failure lab checklist

| # | Failure | How to trigger | Expected alert |
|---|---------|----------------|----------------|
| 1 | Late backup | Stop a backup job; wait >1.25x cadence | LATE |
| 2 | Failed backup | Stop job for >2x cadence | FAILED |
| 3 | Failed PBS task | Mark a PBS task as error in fake PBS | task-failed alert |
| 4 | Verification missing | No verify run for >7 days | verify-missing alert |
| 5 | Disk almost full | Fake datastore at >90% used | disk-full alert |
| 6 | PBS unreachable | Revoke/break API token or stop fake PBS | can't-read-PBS alert |

Document: trigger steps, observed alert, notification channel (Telegram/email), recovery alert.
