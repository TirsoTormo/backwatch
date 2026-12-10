# Backwatch — 6-Failure Lab Checklist

Run this before each release to verify the alert engine catches every failure class.
Use the fake PBS (`shared/fakepbs` or the test helpers in `server/`) to trigger states deterministically.

---

## Setup

1. Start server + agent locally (`go run ./server/cmd/backwatch-server` and `go run ./agent/cmd/backwatch-agent`).
2. Point agent at the fake PBS.
3. Configure at least one notifier (Telegram or email) in `server.yaml`.
4. Open the dashboard at `http://localhost:8080`.

For each failure: trigger it, wait up to 2 poll cycles (≤10 min), verify alert fires both on the dashboard and via the notifier, then resolve it and verify recovery message.

---

## Failure 1 — Late backup

**Trigger:** In the fake PBS, freeze the last snapshot timestamp so that
`age > 1.25 * cadence + margin` but `age < 2 * cadence`.

**Expected:**
- Dashboard: group shows **LATE** badge
- Notifier: "Late backup: `<group>` — last seen `<age>` ago (expected every `<cadence>`)"

**Recovery:** Advance the snapshot timestamp (simulate a new backup). Verify the group returns to **OK** and a recovery message is sent.

**Result:** ☐ PASS / ☐ FAIL — notes:

---

## Failure 2 — Failed backup (never arrived)

**Trigger:** Freeze the timestamp so `age > 2 * cadence`.

**Expected:**
- Dashboard: group shows **FAILED** badge
- Notifier: "Failed backup: `<group>` — no snapshot in `<age>`"
- After `reminder_interval`, a second reminder fires without manual intervention

**Recovery:** Advance snapshot timestamp. Verify **OK** + recovery message.

**Result:** ☐ PASS / ☐ FAIL — notes:

---

## Failure 3 — Failed PBS task

**Trigger:** In the fake PBS, inject a task with `status: error` for a known group.

**Expected:**
- Dashboard: task shown with error state
- Notifier: "PBS task failed: `<task description>`"

**Recovery:** Remove or resolve the errored task. Verify alert clears.

**Result:** ☐ PASS / ☐ FAIL — notes:

---

## Failure 4 — Verification missing

**Trigger:** In the fake PBS, set the last verify timestamp for a datastore older than 7 days (or omit it entirely).

**Expected:**
- Dashboard: datastore shows **VERIFY MISSING** badge
- Notifier: "Verification overdue: datastore `<name>` — last verified `<age>` ago"

**Recovery:** Advance the verify timestamp to now. Verify alert clears.

**Result:** ☐ PASS / ☐ FAIL — notes:

---

## Failure 5 — Datastore disk almost full

**Trigger:** In the fake PBS report, set `avail` low enough that `used/total > 0.90`.

**Expected:**
- Dashboard: datastore shows **DISK FULL** badge
- Notifier: "Disk alert: datastore `<name>` is `<pct>%` full (`<avail>` free)"

**Recovery:** Raise `avail`. Verify badge and alert clear.

**Result:** ☐ PASS / ☐ FAIL — notes:

---

## Failure 6 — PBS unreachable

**Trigger:** Stop the fake PBS (or revoke the API token so it returns 403).

**Expected:**
- Dashboard: agent shows **CAN'T READ PBS** status
- Notifier: "Agent `<id>` cannot reach PBS — last report `<age>` ago"
- Subsequent polls do NOT repeat the alert until `reminder_interval` has passed

**Recovery:** Restart fake PBS / restore token. Verify **OK** and recovery message.

**Result:** ☐ PASS / ☐ FAIL — notes:

---

## Sign-off

| # | Failure | Result | Tester | Date |
|---|---------|--------|--------|------|
| 1 | Late backup | | | |
| 2 | Failed backup | | | |
| 3 | Failed PBS task | | | |
| 4 | Verification missing | | | |
| 5 | Disk almost full | | | |
| 6 | PBS unreachable | | | |
