# Hito 1 plan — Agent reads PBS and computes cadence

Goal: the agent connects to PBS (TLS fingerprint pinning, namespaces), reads
datastores/groups/snapshots/tasks, computes per-group intervals/cadence/age, and
emits a `report.Report` (v1). Verified only against a **fake PBS** in this
milestone; real-PBS verification is left as `TODO(verify)` for the owner.

## Design resolutions (controller decisions for this milestone)

- **Where cadence/state live:** pure functions in a new MIT package
  `shared/cadence`. The agent fills `Report.Groups[].RecentIntervalsSec` (raw,
  newest-first) so the server stays the authoritative state owner later, but the
  classification math is written and table-tested here (the spec requires "table
  tests for cadence and states" in Hito 1). The agent may also compute state for
  its own logs; the server will own thresholds and manual-schedule overrides in
  Hito 2/3.
- **State model:** `OK | LATE | FAILED | LEARNING`. `LEARNING` when there are
  fewer than 3 snapshots (no reliable cadence) — never `FAILED` for lack of data.
- **Thresholds (proposal, configurable later):** margin 5m. `age < 1.25*cadence+margin` → OK;
  `age < 2*cadence` → LATE; else FAILED.
- **Config:** YAML + env override, prefix `BACKWATCH_AGENT_`. Secrets preferred
  via env (`BACKWATCH_AGENT_TOKEN`, `BACKWATCH_AGENT_PBS_SECRET`).
- **Module path** stays the placeholder `github.com/backwatch/backwatch`.
- **No server exists yet:** the sender POSTs to the configured `server_url`;
  tested against an `httptest` server. Connection failures are logged, not fatal.

## Environment notes for every implementer

- Go is at `~/.local/go`. Start every shell with:
  `export PATH="$HOME/.local/go/bin:$PATH" GOFLAGS=-mod=mod`
- Must pass before reporting DONE: `gofmt -l .` (empty), `go vet ./...`,
  `go test ./...`, and `CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build ./...`.
- Follow TDD. Commit with a clear `feat:`/`test:` message and the
  `Co-Authored-By: Claude Opus 4.8 <noreply@anthropic.com>` trailer.
- Never invent PBS API fields: anything not confirmable without a real PBS gets a
  `// TODO(verify): ...` comment. Record confirmed/unconfirmed items in
  `docs/pbs-api-notes.md`.
- Keep dependencies at zero unless unavoidable; if you add one, record it in
  `DECISIONS.md` with a one-line reason.

## File structure

```
shared/cadence/cadence.go          + cadence_test.go     (MIT)
agent/internal/config/config.go    + config_test.go
agent/internal/pbs/client.go       (transport: fingerprint TLS + auth)
agent/internal/pbs/api.go          (typed reads)
agent/internal/pbs/fakepbs/        (test fake PBS server + example JSON)
agent/internal/collect/collect.go  + collect_test.go     (build report, anonymize)
agent/internal/sender/sender.go    + sender_test.go      (POST w/ Bearer)
agent/cmd/backwatch-agent/main.go  (wire: version | run)
```

---

## Task 1 — shared/cadence: median cadence, age, and state (MIT, TDD)

Pure functions, no I/O. In package `cadence`, in `shared/cadence/`.

Implement:
- `MedianIntervalsSeconds(intervals []int64) (int64, bool)` — median of the given
  intervals; `ok=false` if fewer than 2 intervals (i.e. <3 snapshots).
- `IntervalsFromTimes(times []time.Time) []int64` — given snapshot times
  (any order), sort descending and return gaps in seconds, newest-first, capped
  at the most recent 10 snapshots (→ up to 9 intervals).
- `type State string` with `OK`, `LATE`, `FAILED`, `LEARNING`.
- `Classify(age, cadence time.Duration, margin time.Duration, haveCadence bool) State`:
  - `haveCadence == false` → `LEARNING`.
  - `age < 1.25*cadence + margin` → `OK`.
  - `age < 2*cadence` → `LATE`.
  - else → `FAILED`.

Acceptance (write these as table tests, plus more):
- cadence 60m, age 65m, margin 5m → OK (65 < 75+5).
- cadence 60m, age 90m → LATE (90 < 120).
- cadence 60m, age 130m → FAILED (130 ≥ 120).  (covers the "2h10m" spec example)
- 2 snapshots total → cadence ok=false → LEARNING regardless of age.
- even vs odd interval counts both produce a correct median.
- unsorted input to `IntervalsFromTimes` yields newest-first intervals.
- more than 10 snapshots → only the newest 10 are used.

## Task 2 — agent config: YAML + env override (TDD)

Package `config` in `agent/internal/config/`. Mirror `deploy/agent.yaml.example`.

- `type Config` with: `ServerURL`, `AgentToken`, `PollInterval time.Duration`
  (default 5m), `AnonymizeNames bool`, and nested `PBS{ BaseURL, TokenID,
  TokenSecret, Fingerprint }`.
- `Load(path string) (Config, error)`: read YAML if the path exists, then apply
  env overrides. Env wins over file. Support at least:
  `BACKWATCH_AGENT_SERVER_URL`, `BACKWATCH_AGENT_TOKEN`,
  `BACKWATCH_AGENT_POLL_INTERVAL`, `BACKWATCH_AGENT_ANONYMIZE_NAMES`,
  `BACKWATCH_AGENT_PBS_BASE_URL`, `BACKWATCH_AGENT_PBS_TOKEN_ID`,
  `BACKWATCH_AGENT_PBS_SECRET`, `BACKWATCH_AGENT_PBS_FINGERPRINT`.
- Validate required fields (server_url, pbs.base_url, pbs.token_id,
  pbs.token_secret, pbs.fingerprint) and return a clear error listing what's missing.
- `String()` / logging helpers must redact token_secret and agent_token.

Acceptance (table/unit tests):
- file-only load populates all fields; env overrides a file value; env-only load
  (no file) works; missing required field → descriptive error; secrets never
  appear in the redacted string.
- Choosing a YAML library is allowed (record it in DECISIONS.md). Prefer
  `gopkg.in/yaml.v3`.

## Task 3 — agent/pbs client + fake PBS (TDD)

Two files plus a fake server. Transport first, then typed reads.

`client.go`:
- `NewClient(baseURL, tokenID, tokenSecret, fingerprint string) (*Client, error)`.
- TLS: pin the server certificate by **SHA-256 fingerprint** using a custom
  `tls.Config{InsecureSkipVerify: true, VerifyConnection: ...}` that compares the
  leaf cert's SHA-256 to the configured fingerprint (accept colon-separated or
  bare hex, case-insensitive). **Never** a plain insecure client.
- Sets header `Authorization: PBSAPIToken=<tokenID>:<tokenSecret>` on every request.
- A `get(ctx, path) ([]byte, error)` that targets `BaseURL + /api2/json + path`
  and returns the decoded `data` field, with clear errors on non-2xx.

`api.go` — typed reads (shape confirmed against the fake; fields unconfirmable
without real PBS get `// TODO(verify):`):
- `Datastores(ctx)`, `Namespaces(ctx, store)`, `Groups(ctx, store, ns)`,
  `Snapshots(ctx, store, ns)`, `DatastoreUsage(ctx)`, `FailedBackupTasks(ctx)`.
- Return small internal structs (not the wire `report` types). Respect namespaces.

`fakepbs/`:
- An `httptest.NewTLSServer` handler returning representative JSON for the routes
  in `docs/pbs-api-notes.md`. Export a helper to start it and expose its cert
  fingerprint so tests can pin it.

Acceptance:
- fingerprint match → requests succeed; wrong fingerprint → connection error.
- auth header present and correctly formatted.
- each read parses the fake's JSON into the expected structs across ≥2 namespaces
  (root `""` and a named one).
- non-2xx from PBS → descriptive error.

## Task 4 — collect + sender + loop + main wiring (TDD)

`collect.go`:
- `Build(pbsData..., anonymize bool, now time.Time) report.Report`: assemble the
  v1 report. Set `ReportVersion = report.Version`, `SentAt = now` (RFC3339),
  per-group `RecentIntervalsSec` via `cadence.IntervalsFromTimes`, sizes,
  verify state/time, datastores (prefer PBS-provided fill date; else leave empty —
  do NOT estimate in Hito 1, leave `// TODO`), failed tasks, and
  `DeletedSnapshotsSinceLast = 0` for now (real diffing is server-side later).
- When `anonymize` is true, replace namespace/backup_id-derived names with a
  stable hash (e.g. first 12 hex of SHA-256); the mapping must be deterministic.
- If PBS was unreachable, produce a report with `PBS.Reachable=false` and a
  non-secret `PBS.Error` and empty datasets — never omit the report.

`sender.go`:
- `Send(ctx, serverURL, agentToken string, r report.Report) error`: POST JSON to
  `serverURL + /api/v1/reports` with `Authorization: Bearer <agentToken>` and
  `Content-Type: application/json`. Non-2xx → error. Tested with `httptest`.

`main.go`:
- Keep `version`. Add `run [--config path] [--once]`: load config, build a PBS
  client, collect once, send once; without `--once`, loop every `PollInterval`.
  On PBS read failure, still send an unreachable report and keep looping.
- Use `log/slog`; redact secrets.

Acceptance:
- `Build` fills a valid v1 report from fake data; anonymize hides real names and
  is deterministic; unreachable path yields reachable=false + error, no panic.
- `Send` posts to the right path with the Bearer header; non-2xx → error.
- `go run ./agent/cmd/backwatch-agent run --config <tmp> --once` against a fake
  PBS + httptest server completes one cycle and exits 0.
