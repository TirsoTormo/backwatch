# Hito 3 plan — Alert engine, channels, weekly summary

Turns the Hito 2 rule engine's *conditions* (recomputed each report) into
*alerts* with memory: fire once when a problem appears, remind while it stays
broken, announce recovery when it clears, and never spam on success. Delivers
alerts through pluggable channels (Telegram + email first) and sends a weekly
summary.

Prereqs met by Hito 2: `rules.Engine.Conditions(ctx, agentID, now)` returns
`[]rules.Condition{Kind,Severity,GroupID,Datastore,Message}`. Ingest already
runs `Evaluate` after each report. Report carries `PBS.Reachable` / `PBS.Error`
but the server does **not** persist them yet.

## Design decisions (proposals — confirm before they bite)

- **Alerts have state in the DB.** A new `alerts` table keyed by a stable
  identity `(agent_id, kind, subject)` where subject = group label or datastore
  name (or "" for agent-level). Columns: state (`firing`/`resolved`),
  severity, message, first_seen, last_seen, last_notified, resolved_at,
  notified_count. This is what gives dedup, reminders, and recovery.
- **"Can't read PBS" is a first-class alert.** Persist per-agent reachability at
  ingest (report.PBS) and synthesize an `agent_unreadable` condition when the
  last report says unreachable. An agent that stops reporting at all (stale
  `last_report_at`) becomes `agent_down` — evaluated on the periodic tick, not
  only at ingest (a silent agent sends no report to trigger on).
- **Notifier interface, fan-out.** `type Notifier interface { Name() string;
  Notify(ctx, Alert) error }`. A `MultiNotifier` fans out and isolates failures
  (one channel down must not block others). Telegram (Bot API) and email
  (`net/smtp`) ship first; ntfy/Discord/webhook are later and must slot in
  behind the same interface. **Tests inject a fake transport — no real network,
  no real sends, ever.**
- **Reminder cadence + recovery.** Fire on first firing; re-notify (reminder)
  no more than once per `reminder_interval` (default 6h) while still firing;
  on clear, send one recovery notice and mark resolved. Never notify for OK.
- **Evaluation loop.** `serve` runs a ticker (default 60s) that re-evaluates all
  agents, updates alert state, and dispatches due notifications; ingest also
  triggers an immediate evaluation for snappy alerts. Both go through the same
  alert-state transition code (idempotent).
- **Secrets.** Channel tokens/SMTP passwords are `secret` (self-redacting),
  loaded from env first (`BACKWATCH_SERVER_TELEGRAM_TOKEN`, `..._SMTP_PASSWORD`),
  never logged, never rendered on the dashboard.
- **Weekly summary.** A digest (counts by state, still-firing alerts, recoveries
  in the last 7d, datastores near full) sent on a schedule (default Mon 09:00
  local). Compose is pure + table-tested; sending reuses the notifiers.

## Files (expected)

```
server/internal/store/migrations/003_alerts_pbs.sql   (alerts table + agent PBS cols)
server/internal/store/store.go                         (+ alert CRUD, PBS persist, agent-down query)
server/internal/alerts/alerts.go      + test           (state machine: fire/remind/recover)
server/internal/alerts/summary.go     + test           (weekly digest compose)
server/internal/notify/notify.go      + test           (Notifier, MultiNotifier, fakes)
server/internal/notify/telegram.go    + test           (Bot API, injected http client)
server/internal/notify/email.go       + test           (net/smtp, injected sender)
server/internal/config/config.go      + test           (notifiers + schedule config)
server/internal/ingest/ingest.go                       (persist PBS; trigger alert eval)
server/cmd/backwatch-server/main.go                    (ticker loop, build notifiers, wire)
deploy/server.yaml.example                             (document notifier config)
```

## Tasks

### H3-T1 — alert state + PBS persistence (store)
Migration 003: `alerts` table (identity + state columns above) and add
`pbs_reachable INTEGER, pbs_error TEXT, pbs_checked_at TEXT` to `agents`.
Store methods: `UpsertAgentPBS(agentID, reachable, errMsg, at)`,
`GetAlert(agentID, kind, subject)`, `UpsertAlert(Alert)`,
`ListFiringAlerts()`, `ResolveAlert(id, at)`, and `AgentsStaleSince(cutoff)`.
Ingest sets PBS fields from report.PBS. Table/DB tests.
Acceptance: PBS fields persist; alert rows round-trip; stale-agent query works.

### H3-T2 — alert engine (transitions)
`alerts.Engine` consuming `rules.Engine.Conditions` + synthesized
`agent_unreadable`/`agent_down`. For each current condition: open a firing alert
if none, update last_seen; for each previously-firing alert no longer present:
resolve + emit a recovery `Notification`. Decide which notifications are *due*
(new firing, reminder past interval, recovery) and return them; persist state.
Pure transition logic unit-tested with a fake clock and an in-memory/temp-DB
store. Acceptance (table tests): first-fire, dedup (no re-notify before
interval), reminder (after interval), recovery, never-on-OK, agent_down on
stale, agent_unreadable on PBS error.

### H3-T3 — notifiers (Telegram + email) behind an interface
`notify.Notifier`, `MultiNotifier` (fan-out, per-channel error isolation,
context timeout). `telegram` uses the Bot API with an **injected** `*http.Client`
(tests hit a httptest server, assert payload, never the real API). `email` uses
`net/smtp` with an **injected** send func (tests capture the message). Messages
are plain, metadata-only, no secrets. Acceptance: each notifier formats +
"sends" via its fake; MultiNotifier keeps going when one fails.

### H3-T4 — weekly summary
`alerts.Summary` compose: pure function from store snapshots → a digest struct →
rendered text/HTML-safe body. A scheduler helper computes the next send time and
the `serve` loop fires it; sending reuses notifiers. Acceptance: compose is
table-tested on fixed inputs; schedule math tested (next Monday 09:00, DST-safe
enough for homelab).

### H3-T5 — wiring + config
Extend `config.Config` with `Notifiers []NotifierConfig` (+ secrets from env),
`ReminderInterval`, `TickInterval`, `SummarySchedule`. Build the notifier set
from config in `serve`; run the evaluation ticker + weekly-summary timer with
graceful shutdown; ingest triggers an immediate eval. Update
`deploy/server.yaml.example`. Acceptance: config round-trips (secrets redacted);
a main-level test drives report→alert→fake-notifier end to end.

## Definition of done
A report that makes a group FAILED produces exactly one firing alert delivered
to a (fake in tests) notifier, a reminder after the interval, and a single
recovery when the next report is on time — with the weekly summary composed from
real stored state. All gates green incl. arm64. Then **stop for owner approval**
and merge `hito-3-alerts` into `main`. Carry-over to honor: the mass-deletion
latching note from the T4 review (alerts must latch a condition seen once, since
`prev_snapshot_count` only survives one report window).

## Carried debt / not in Hito 3
ntfy/Discord/webhook channels (later, same interface); Resend email provider;
the Hito 1 `TODO(verify)` PBS API sweep (needs a real PBS); real end-to-end send
against live Telegram/SMTP (manual, owner-run with real secrets).
