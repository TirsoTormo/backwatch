# Hito 2 plan — Server: ingest, storage, rule engine, dashboard

Goal: the AGPL server receives authenticated reports from agents, stores them in
SQLite (including `last_report_at` per agent), runs the rule engine that turns
stored metadata into per-group states and alerts conditions, and serves a
password-gated htmx dashboard. No external alert channels yet (that is Hito 3) —
this milestone computes and displays conditions; Hito 3 sends them.

## Controller design decisions for this milestone

- **Auth agent→server:** Bearer token (confirmed). The server stores only a hash
  of each agent token (SHA-256), never the plaintext. Tokens are minted by a
  server subcommand `agent-token add [--name X]` which prints the plaintext ONCE.
- **SQLite driver:** `modernc.org/sqlite` (pure Go, no CGO) so the server also
  cross-compiles to arm64. Record in DECISIONS.md ledger. Open the DB with WAL
  mode and `_pragma=busy_timeout(5000)`.
- **Migrations:** embedded SQL files via `embed`, applied in order, tracked by a
  `schema_migrations(version)` table. Idempotent on startup.
- **Report contract extension (additive, stays v1):** add `SnapshotCount int`
  (`json:"snapshot_count,omitempty"`) to `report.Group` so the server can detect
  mass-deletion by diffing consecutive counts. The agent (collect) fills it from
  the number of snapshots matched to the group. v1 is unreleased, so this is a
  compatible addition, not a version bump. This is the only agent-side change.
- **Rule engine ownership:** the server owns thresholds and state. It uses
  `shared/cadence` for the math. Manual per-group schedule override lives in the
  DB (a nullable `pinned_interval_sec` on the group). Defaults from DECISIONS.md:
  margin 5m, verify staleness 7d, disk horizon 14d or >90%, size anomaly ≥50%
  drop vs recent median, mass deletion >10 snapshots or >50% of the group.
- **Server config:** YAML + env, prefix `BACKWATCH_SERVER_`. The dashboard MUST
  NOT start without an `admin_password` (or its env) — the server exits with a
  clear error if it is missing.
- **Dashboard auth:** HTTP Basic auth over the whole UI (simple, dependency-free)
  with a constant-time password compare; username fixed to `admin` (proposal).
  The ingest API (`/api/v1/reports`) uses Bearer, not Basic.
- **Dashboard stack:** `html/template` server-rendered + htmx loaded from a
  vendored static file under `server/internal/web/static/` (no CDN, no JS build).

## Environment notes for every implementer
- Go at ~/.local/go. Prefix every shell: `export PATH="$HOME/.local/go/bin:$PATH" GOFLAGS=-mod=mod`
- Server code lives under `server/` (AGPL). It MAY import `shared/` (MIT). It must
  NOT import `agent/` code. Agent must still never import `server/`.
- Gates before DONE: `gofmt -l .` empty, `go vet ./...`, `go test ./...` (and
  `-race` for the server packages), `go build ./...`, and
  `CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build ./...`.
- TDD. Small commits with the `Co-Authored-By: Claude Opus 4.8 <noreply@anthropic.com>` trailer.
- No inventing: anything still unverified about PBS stays behind existing
  `TODO(verify)`; do not silently "confirm" fields.
- Minimal deps: only `modernc.org/sqlite` is new this milestone; record it.

## File structure

```
shared/report/report.go                          (+SnapshotCount field; +golden test)
agent/internal/collect/collect.go                (fill SnapshotCount)
server/internal/config/config.go   + test        (AGPL)
server/internal/store/store.go     + test        (SQLite, modernc)
server/internal/store/migrations/*.sql           (embedded)
server/internal/ingest/ingest.go   + test        (Bearer auth + POST /api/v1/reports)
server/internal/rules/rules.go     + test        (state/verify/disk/anomaly engine)
server/internal/web/web.go         + templates/  + static/   (htmx dashboard, Basic auth)
server/cmd/backwatch-server/main.go              (version | serve | agent-token add)
```

---

## Task 1 — report contract extension + server config

Part A (shared + agent):
- Add `SnapshotCount int `json:"snapshot_count,omitempty"`` to `report.Group`.
- In `agent/internal/collect`, set it to the number of snapshots matched to the
  group. Update/extend collect tests to assert it. Add a golden-JSON test in
  `shared/report` pinning v1 field names (protects the contract the server reads).

Part B (server config): package `config` in `server/internal/config/` mirroring
`deploy/server.yaml.example`.
- `type Config{ Listen string (default ":8080"); DBPath string (default "/data/backwatch.db" — but for tests allow any); AdminPassword secret }`. Reuse the
  secret-redaction pattern from the agent (a local unexported `secret` type with
  String/GoString/Reveal, or factor a tiny shared helper — your call, but no
  secret may print under %v/%s/%#v).
- `Load(path)`: YAML then env overrides `BACKWATCH_SERVER_LISTEN`,
  `BACKWATCH_SERVER_DB_PATH`, `BACKWATCH_SERVER_ADMIN_PASSWORD`. Validate that
  AdminPassword is non-empty → else a clear error "admin_password is required".
Acceptance: file/env/precedence tests; missing admin_password → error; redaction test incl. %#v.

## Task 2 — SQLite store (modernc) + migrations

Package `store` in `server/internal/store/`.
- `Open(dbPath string) (*Store, error)`: open with `modernc.org/sqlite`, enable
  WAL + busy_timeout, run embedded migrations (ordered `001_init.sql`, ...),
  record applied versions in `schema_migrations`.
- Schema (first migration):
  - `agents(id INTEGER PK, name TEXT, token_hash TEXT UNIQUE NOT NULL, created_at, last_report_at)`
  - `groups(id INTEGER PK, agent_id, datastore, namespace, backup_type, backup_id,
    last_snapshot_at, last_snapshot_size, last_verify_state, last_verify_at,
    recent_intervals_json, snapshot_count, pinned_interval_sec NULL, state TEXT,
    state_since, updated_at, UNIQUE(agent_id,datastore,namespace,backup_type,backup_id))`
  - `datastores(id, agent_id, name, used_bytes, total_bytes, estimated_full_at, updated_at, UNIQUE(agent_id,name))`
  - `failed_tasks(id, agent_id, upid UNIQUE, type, status, endtime, seen_at)`
  - `group_size_history(id, group_id, snapshot_at, size_bytes)` — for size-anomaly median (keep last N per group, e.g. 20).
- Methods (enough for ingest + rules + web): `AgentByTokenHash`, `AddAgent(name, tokenHash)`, `TouchAgentReport(agentID, at)`, `UpsertGroup(...)`, `UpsertDatastore(...)`, `RecordFailedTask(...)`, `ListGroups`, `ListDatastores`, `ListAgents`, `AppendSizeHistory`, `RecentSizes(groupID, limit)`, and whatever the rule engine needs to read/write state.
Acceptance: open a temp DB (`t.TempDir()`), migrations apply and are idempotent on re-open; CRUD round-trips; UNIQUE upserts update rather than duplicate; `-race` clean. Use context-aware queries.

## Task 3 — ingest endpoint + Bearer auth + token admin

Package `ingest` in `server/internal/ingest/`.
- `Handler(store)` serving `POST /api/v1/reports`:
  - Require `Authorization: Bearer <token>`; hash the presented token (SHA-256)
    and look up the agent via `AgentByTokenHash`; unknown/missing → 401 (no detail
    leak). Constant-time not required for a hash lookup, but do not echo the token.
  - Decode JSON `report.Report`. Reject `ReportVersion != report.Version` with 400
    and a clear message, logged.
  - Persist: upsert groups/datastores, record failed tasks, append size history,
    `TouchAgentReport(agentID, now)`. Return 202/200 with a tiny JSON ack.
  - The rule engine (Task 4) is invoked here after persisting (inject it as a
    dependency/interface so ingest stays testable without full rules).
- Token admin lives in main (Task 6) but the hashing helper (`HashToken`) and a
  `GenerateToken()` (crypto/rand, base64url, ≥32 bytes) live in this package.
Acceptance (httptest): valid Bearer + valid report → 2xx and rows persisted + last_report_at updated; unknown token → 401; wrong report_version → 400; malformed JSON → 400. Token never logged.

## Task 4 — rule engine

Package `rules` in `server/internal/rules/`. Pure-ish: reads stored state, writes
computed state; no HTTP.
- `type Engine` with configurable thresholds (defaults from DECISIONS.md).
- `Evaluate(ctx, store, agentID, now)`:
  - For each group: compute cadence via `cadence.MedianIntervalsSeconds` on the
    stored intervals (or use `pinned_interval_sec` if set), age from
    `last_snapshot_at` vs `now`, and `cadence.Classify` → state. <3 snapshots →
    LEARNING. Persist state + `state_since` when it changes.
  - Verification: flag groups whose `last_verify_state=="failed"` or whose
    `last_verify_at` is older than the staleness window (or never verified with
    snapshots present).
  - Disk: for each datastore, if `estimated_full_at` present and within the
    horizon, or usage >90%, mark a disk condition. If PBS gave no estimate, leave
    estimation as a documented `// TODO` (do not fake a date).
  - Anomalies: size — newest size < 50% of the median of `RecentSizes`; mass
    deletion — `snapshot_count` dropped >10 or >50% vs the previous stored count.
  - Return a list of "conditions" (a struct: kind, group/datastore ref, severity,
    message) that Hito 3 will turn into alerts, and that the dashboard shows now.
    Persisting conditions to a table is optional this milestone (your call;
    if you don't persist, recompute for the dashboard).
Acceptance (table tests, no DB needed where possible — operate on in-memory inputs
or a temp-DB store): the 1h-cadence→2h10m→FAILED case end to end; LEARNING for new
groups; verify-stale detection; disk >90%; size drop ≥50%; mass deletion >10.

## Task 5 — htmx dashboard with Basic auth

Package `web` in `server/internal/web/`.
- `Handler(store, rules, adminPassword)` serving the UI under Basic auth
  (username `admin`, constant-time compare of the password; realm "backwatch").
  Missing/empty adminPassword must have been rejected at config load, but the
  handler also defends (never serve without a password).
- Pages (server-rendered `html/template`, htmx for partial refresh, vendored
  `htmx.min.js` in static/):
  - Overview: counts (OK/LATE/FAILED/LEARNING), list of groups with state + age +
    last snapshot; datastores with usage bars + estimated full; failed tasks;
    agents with last_report_at (and a visual "stale" hint if old — the future
    "agent down" rule, shown but not alerted).
  - An htmx endpoint that returns the group table partial for periodic refresh.
- No secrets in HTML or logs. Escape all template data (html/template does this;
  don't use `template.HTML` on user/PBS data).
Acceptance (httptest): no/incorrect credentials → 401 with WWW-Authenticate;
correct → 200 containing expected group/datastore text; the partial endpoint
returns just the fragment. A group in FAILED state renders as failed.

## Task 6 — server main wiring

`server/cmd/backwatch-server/main.go`:
- Keep `version`.
- `agent-token add [--name X] [--db path|--config path]`: open store, generate a
  token, store its hash, print the plaintext token ONCE to stdout with a note that
  it won't be shown again.
- `serve [--config path]`: load config (exit non-zero without admin_password),
  open store, build rules engine, mount ingest (`/api/v1/*`) and web (`/`) on one
  `http.ServeMux`, listen on cfg.Listen, graceful shutdown on SIGINT/SIGTERM.
- slog; log the redacted config at startup.
Acceptance: `version` works; `serve` without admin_password exits with a clear
error; a Go test (package main) starts the server on a random port, mints a token
via the store, POSTs a valid report with the Bearer token, and GETs `/` with Basic
auth asserting the group appears — the full ingest→rules→dashboard path.

## Definition of done for Hito 2
`docker`-free local run: `backwatch-server serve` ingests a report from the real
`backwatch-agent` (pointed at the fake PBS) and shows it on the password-gated
dashboard with a computed state. All gates green incl. arm64 cross-build. Deps:
only `modernc.org/sqlite` added, recorded in DECISIONS.md.
