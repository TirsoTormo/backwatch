# Hito 5 — v1 Feature-Complete Design

**Date:** 2026-12-10
**Status:** approved (roadmap shape) → implementation
**Goal:** close the two remaining v1 feature gaps so Backwatch is feature-complete
against PROMPT.md's v1 list. No real-PBS work here (that's Hito 6).

## Scope

Two independent workstreams:

- **A. Alert channels** — add ntfy, Discord, webhook, and Resend behind the
  existing `notify.Notifier` interface (feature #6; only Telegram + email exist today).
- **B. Disk fill-date projection** — compute `EstimatedFullAt` server-side from
  historical usage (feature #4; the rule already consumes `EstimatedFullAt`, but
  nothing populates it — the agent sends none by design).

Out of scope: anything needing a real PBS, the lab checklist, production hardening
(all Hito 6).

---

## Workstream A — Alert channels

Each channel is a `Notifier` (`Name() string`, `Notify(ctx, Message) error`)
following the `Telegram` pattern exactly: stdlib `net/http`, nil-client default
with `defaultNotifyTimeout`, status-code check with a 1 KiB redacted body
snippet, and `redactSecret`/`safeError` so no secret leaks into errors or logs.

### Channels

- **ntfy** (`server/internal/notify/ntfy.go`)
  POST text body to `<server>/<topic>`. Default server `https://ntfy.sh`.
  Headers: `Title` (from `formatTitle`), `Priority` mapped from severity
  (critical→urgent/5, warning→high/4, info→default/3). Optional `Authorization:
  Bearer <token>` for protected topics. Secret: token.
  Config: `ntfy_server` (default https://ntfy.sh), `ntfy_topic`, `token` (reuse
  existing secret `Token` field).

- **Discord** (`server/internal/notify/discord.go`)
  POST JSON `{"content": <formatText, truncated to 2000 chars>}` to a Discord
  webhook URL. The whole URL is the secret (embeds a token), so redact it in errors.
  Config: `webhook_url` (secret).

- **webhook** (`server/internal/notify/webhook.go`)
  Generic POST of JSON `{"title","body","severity"}` to a user URL. Optional
  `Authorization` header value (secret) sent verbatim if set. For custom
  integrations. Config: `url`, optional `auth_header` (secret).

- **Resend** (`server/internal/notify/resend.go`)
  Email via the Resend HTTP API: POST `https://api.resend.com/emails` with
  `Authorization: Bearer <api_key>`, JSON `{from, to[], subject=formatTitle,
  text=Body}`. An alternative email transport to SMTP. Secret: api_key.
  Config: `api_key` (secret), `from`, `to[]` (reuse existing `From`/`To` fields).

### Config changes (`server/internal/config/config.go`)

Extend `NotifierConfig` with: `ntfy_server`, `ntfy_topic`, `webhook_url` (secret),
`url`, `auth_header` (secret), `api_key` (secret). Reuse `Token`, `From`, `To`
where natural. Comment on `Type` becomes the full union.

Extend `validate()` with a `case` per new type (required-field checks), and
`buildNotifier()` (alerting.go) with a `case` per type constructing the notifier.

Env secret overrides (first notifier of each type), new constants:
- `BACKWATCH_SERVER_NTFY_TOKEN`
- `BACKWATCH_SERVER_DISCORD_WEBHOOK_URL`
- `BACKWATCH_SERVER_WEBHOOK_AUTH`
- `BACKWATCH_SERVER_RESEND_API_KEY`

### Tests

One `*_test.go` per channel using `httptest.Server`: asserts method, path,
headers, JSON/body shape, severity mapping, non-2xx → error, and that the secret
never appears in a returned error. Plus config validation + env-override tests
extended for the new types.

### Docs

Update `deploy/server.yaml.example` notifier examples and the README Alerts line
(restore the full channel list now that it's true) and Configuration table (new env vars).

---

## Workstream B — Disk fill-date projection

### New table (migration)

`disk_samples(agent_id INTEGER, datastore_name TEXT, used_bytes INTEGER,
total_bytes INTEGER, sampled_at TEXT)` — append-only time series, one row per
datastore per report where both used and total are present.

Add an embedded SQL migration following the existing migration pattern.

### Ingest

On report ingest, after `UpsertDatastore`, insert a `disk_samples` row when
`UsedBytes.Valid && TotalBytes.Valid`. Prune rows older than a retention window
(**30 days**, proposal) per datastore to bound growth.

### Projection (`server/internal/store` + consumed by rules)

`EstimateFullAt(samples) (time.Time, bool)`:
- Need ≥ 3 samples spanning ≥ 6h (proposal) to avoid noise; else no estimate.
- Least-squares linear fit of `used` vs time → slope (bytes/sec).
- If slope ≤ 0 (flat or shrinking) → no estimate.
- Project when `used` reaches `total`: `full = now + (total-used)/slope`.
- Return the projected time; the rule's existing `disk_horizon` condition fires
  if it's within `DiskHorizon`.

Populate `Datastore.EstimatedFullAt` server-side before rule evaluation (compute
from the datastore's samples and set the field on the in-memory `Datastore` the
rule engine reads). The rule engine is unchanged.

### Tests

Table tests for `EstimateFullAt`: flat usage → no estimate; steady linear growth
→ correct date within tolerance; shrinking → none; too few / too-short samples →
none. Store test for append + prune.

---

## Build gates

`go build ./...`, `go vet ./...`, `go test ./...`, and `gofmt -l` clean after
each task. Small commits per channel and per projection piece.

## Open decisions resolved (proposals)

- ntfy default server `https://ntfy.sh`; priority mapping urgent/high/default.
- Discord/webhook URL treated as a secret (redacted in errors).
- Resend modeled as a notifier type (not a mode of the email notifier) for a flat factory.
- Disk projection: ≥3 samples, ≥6h span, 30-day retention, least-squares slope.
