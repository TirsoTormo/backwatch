# Handoff — resume here

Snapshot of where Backwatch stands and exactly what to do next, so work can
resume cold on another day. Written 2026-12-09.

## TL;DR — next action

**Hito 2 is merged to `main`** (merge `b2519a6`, pushed to origin).
**Hito 3 is code-complete** on branch `hito-3-alerts` (T1–T5 done and
committed; see `docs/plans/hito-3.md`). Next action is the **milestone
boundary**: owner review + merge `hito-3-alerts` into `main`. Hito 3 commits
are local (not pushed yet).

Hito 3 adds: alerts table + per-agent PBS reachability (store), the alert
state machine (fire/remind/recover, agent_down/unreadable) in
`server/internal/alerts/`, Telegram+email notifiers behind an interface in
`server/internal/notify/`, a weekly summary, and the serve-loop wiring
(ticker + ingest kick + weekly timer, graceful shutdown).

Outstanding review debt to close when convenient: formal **code-quality
review** of most server tasks was skipped (only H2-T4 had a second-agent
review); all have green tests + passed gates. Note: the H3 alert engine was
delegated to agy up to T2; T4/T5 were written directly after the agy delegate
hit its weekly quota (resets ~2026-12-17).

Live-send verification (real Telegram/SMTP) is NOT done — tests use fakes;
the owner should do a one-off real send with real secrets.

## How this project is being built

- Workflow: **subagent-driven development**. Per task: dispatch an implementer
  subagent → spec-compliance review → code-quality review → fix loop → commit.
  Tasks run continuously *within* a milestone; we **stop at each milestone (Hito)
  boundary for the owner's approval** (owner = Tirso).
- Each milestone has a plan file under `docs/plans/`. The plans contain the full,
  authoritative task breakdown and acceptance criteria — read them, don't
  re-derive. `docs/plans/hito-2.md` already specifies Tasks 3–6 in detail.
- Project rules and closed/open decisions: `CLAUDE.md` and `DECISIONS.md`.

## Current state

| Milestone | Status |
|-----------|--------|
| Hito 0 — scaffolding | ✅ done, on `main` |
| Hito 1 — agent reads PBS, emits report v1 | ✅ done, reviewed, **merged to `main`** (owner-approved) |
| Hito 2 — server: ingest, storage, rules, dashboard | ✅ done, **merged to `main`** (`b2519a6`, pushed) |
| Hito 3 — alert engine, channels, weekly summary | ✅ code-complete on `hito-3-alerts`; awaiting owner approval + merge |

Hito 2 task status (branch `hito-2-server-rules`):

| Task | What | Status |
|------|------|--------|
| H2-T1 | report `snapshot_count` + server config loader | ✅ done, spec+quality reviewed, review fixes applied (commits `e2f67ca`, `068f81d`) |
| H2-T2 | SQLite store + embedded migrations (modernc, CGO-free) | ⚠️ implemented + **spec**-reviewed + tests green incl. `-race` and arm64 cross-build (commit `b15622b`). **Code-quality review NOT yet run** — do it first on resume. |
| H2-T3 | ingest endpoint `POST /api/v1/reports` + Bearer auth + token hashing | ✅ done, tests green + all gates (incl. `-race`, arm64), committed. Implemented via delegated agent (agy/Gemini), reviewed. Formal quality-review pass still skipped. |
| H2-T4 | rule engine (state/verify/disk/anomaly) | ✅ done (`eb09cc7`). agy-implemented + **second-agent code review** + all gates. Added `prev_snapshot_count` (migration 002) for mass-deletion. |
| H2-T5 | htmx dashboard + Basic auth (user `admin`) | ✅ done (`959c9c4`). agy-implemented, reviewed, all gates. Vendored htmx 2.0.4 + brand assets in `server/internal/web/static/`. |
| H2-T6 | server `main` wiring (version/serve/agent-token add) | ✅ done (`0eeddb2`). agy-implemented, reviewed, all gates. End-to-end main_test covers ingest→rules→dashboard. |

Git: branch `hito-2-server-rules`, working tree clean. Remote `origin` =
https://github.com/TirsoTormo/backwatch (public). `main` is pushed; the
`hito-2-server-rules` branch is pushed up to and including this handoff commit.

## Environment (not persisted in shell profile — set each session)

- Go 1.27.5 lives at `~/.local/go` (NOT on PATH). Every shell:
  `export PATH="$HOME/.local/go/bin:$PATH" GOFLAGS=-mod=mod`
- `gh` 2.106 lives at `~/.local/bin/gh`; session is authenticated as `TirsoTormo`
  (token in the system keyring). `git` is on PATH.
- Go is NOT on PATH in the user's own terminal either — add
  `export PATH="$HOME/.local/go/bin:$HOME/.local/bin:$PATH"` to `~/.zshrc` manually
  if wanted (an automated edit to the profile was intentionally blocked).
- Standard gates before any task is DONE (run with the PATH prefix):
  `gofmt -l .` (empty), `go vet ./...`, `go test ./...` (+ `-race` for server pkgs),
  `go build ./...`, and `CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build ./...`.

## What's left in Hito 2 (authoritative detail in docs/plans/hito-2.md)

### H2-T3 — ingest endpoint + Bearer auth (DO THIS NEXT)
New package `server/internal/ingest/`.
- `Handler(store, rulesEngine)` serving `POST /api/v1/reports`:
  - Require `Authorization: Bearer <token>`; SHA-256-hash the presented token and
    look up the agent via `store.AgentByTokenHash`; unknown/missing → 401 (no leak,
    never log the token).
  - Decode `report.Report`; reject `ReportVersion != report.Version` → 400 (logged).
  - Persist via the store: `UpsertGroup` per group, `UpsertDatastore` per datastore,
    `RecordFailedTask` per failed task, `AppendSizeHistory` for each group's newest
    size, and `TouchAgentReport(agentID, now)`. Return 202/200 with a tiny JSON ack.
  - Invoke the rule engine after persisting — inject it as an interface so ingest is
    testable without full rules (the engine doesn't exist until T4; define the
    interface in ingest and pass a no-op in T3 tests, wire the real one in T6).
  - Put `HashToken(string) string` (SHA-256 hex) and `GenerateToken() (string, error)`
    (crypto/rand, base64url, ≥32 bytes) in this package — the store already stores
    only the hash (`token_hash`), and T6's `agent-token add` will use these.
- Store methods available for this: `AgentByTokenHash` (+ `ErrNotFound`),
  `UpsertGroup`, `UpsertDatastore`, `RecordFailedTask`, `AppendSizeHistory`,
  `TouchAgentReport`. Group's `recent_intervals_json` is stored as JSON — marshal
  `report.Group.RecentIntervalsSec` into it.
- Acceptance (httptest): valid Bearer + valid report → 2xx and rows persisted +
  `last_report_at` updated; unknown token → 401; wrong `report_version` → 400;
  malformed JSON → 400; token never logged.

### H2-T4 — rule engine
New package `server/internal/rules/`. Pure-ish: reads stored state, writes computed
state; no HTTP. Uses `shared/cadence`. Thresholds from DECISIONS.md (margin 5m,
verify staleness 7d, disk horizon 14d or >90%, size drop ≥50%, mass deletion >10 or
>50%). `Evaluate(ctx, store, agentID, now)` computes per-group state
(OK/LATE/FAILED/LEARNING, honoring `pinned_interval_sec`), verification flags, disk
conditions, and anomalies (size via `RecentSizes` median; mass deletion via
`snapshot_count` drop vs previous). Returns a list of "conditions" the dashboard
shows now and Hito 3 turns into alerts. Table tests incl. the 1h→2h10m→FAILED case,
LEARNING for new groups, verify-stale, disk >90%, size drop ≥50%, mass deletion >10.

### H2-T5 — htmx dashboard + Basic auth
Brand assets are ready in `docs/brand/` (see its README): serve
`backwatch-app-icon` as the favicon and a symbol/logo variant in the header,
vendored into `server/internal/web/static/` — do not hotlink the repo paths.

New package `server/internal/web/`. Server-rendered `html/template` + vendored
`htmx.min.js` in `static/` (no CDN, no JS build). Whole UI behind HTTP Basic auth
(user `admin`, constant-time password compare; realm "backwatch"); must refuse to
serve without a password. Pages: overview (state counts; groups with state+age+last
snapshot; datastores with usage + estimated-full; failed tasks; agents with
`last_report_at` and a "stale" hint — the future agent-down signal, shown not
alerted) and an htmx partial endpoint for periodic refresh. Escape all template
data; never `template.HTML` on PBS/agent data; no secrets in HTML/logs. Acceptance
(httptest): no/wrong creds → 401 with WWW-Authenticate; correct → 200 with expected
content; partial endpoint returns just the fragment; a FAILED group renders failed.

### H2-T6 — server main wiring
`server/cmd/backwatch-server/main.go`: keep `version`; add `agent-token add
[--name X] [--config path]` (opens store, `GenerateToken`, store its `HashToken`,
print plaintext ONCE) and `serve [--config path]` (load config — exit non-zero
without `admin_password`; open store; build rules engine; mount ingest `/api/v1/*`
and web `/` on one `http.ServeMux`; listen on `cfg.Listen`; graceful shutdown on
SIGINT/SIGTERM; slog; log redacted config). Acceptance: a package-main test starts
the server on a random port, mints a token via the store, POSTs a valid report with
the Bearer token, and GETs `/` with Basic auth asserting the group appears
(full ingest→rules→dashboard path).

### Hito 2 definition of done
`backwatch-server serve` ingests a report from the real `backwatch-agent` (pointed
at the fake PBS from Hito 1) and shows it on the password-gated dashboard with a
computed state. All gates green incl. arm64. Then **stop for owner approval** and
merge `hito-2-server-rules` into `main`.

## After Hito 2 (brief — plan them when reached)

- **Hito 3 — mass-deletion latching (carry-over from T4 review):** the rules
  engine detects `mass_deletion` by comparing a group's `snapshot_count` to
  `prev_snapshot_count`, but `prev` is overwritten on every 5-min upsert — so the
  condition is only visible for the single evaluation window between the two
  reports. The alert engine must latch/persist it when first seen, not assume it
  will still be present on the next poll. Also: the `dropped == MassDeleteAbs`
  (==10) boundary is not directly unit-tested (behaviour is `>`, per spec).
- **Hito 3** — alert engine (state-change + recovery + reminder + "can't read PBS",
  dedup/never-on-success), channels (Telegram + email first, then ntfy/Discord/
  webhook behind a `Notifier` interface), weekly summary.
- **Hito 4** — packaging: `docker compose`, <5-min README, amd64/arm64 binaries,
  GitHub Actions publishing to GHCR, and run the 6-failure lab checklist.

## Open questions for the owner (do not block T3; confirm before they matter)

1. Dashboard auth: HTTP Basic with fixed user `admin` (proposal) — OK, or do you
   want a login form/sessions? (Matters at T5.)
2. Anything to change about the Bearer-token admin UX (`agent-token add` printing
   the token once to stdout)? (Matters at T6.)
3. Real PBS lab access for the Hito 1 `TODO(verify)` sweep — still pending; needed
   before a live end-to-end test (the `/nodes/localhost/tasks` node-name fix is the
   first thing that will break against a real PBS). See `docs/pbs-api-notes.md`.

## Known TODO(verify) debt carried from Hito 1
~20 unverified PBS API assumptions, all flagged in code and listed in
`docs/pbs-api-notes.md`. Most important: the tasks route uses `/nodes/localhost/
tasks` but a real PBS node is named after its hostname — it will 404 live.
