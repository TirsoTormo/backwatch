# PBS API notes

Everything here is a **hint to verify**, not a confirmed contract. Verify each
route and field in the PBS api-viewer (https://pbs.proxmox.com/docs/api-viewer/)
and against the lab PBS before relying on it. Mark anything unverified in code
with `// TODO(verify): ...`.

## Basics (to verify)

- Base URL: `https://HOST:8007/api2/json`
- Auth header with an API token:
  `Authorization: PBSAPIToken=user@realm!tokenname:secret`
- PBS ships a self-signed cert. The agent pins the cert **fingerprint**; it must
  never disable TLS verification.

## Routes that look useful (to verify)

| Purpose | Candidate route |
|---------|-----------------|
| List datastores | `/admin/datastore` |
| Namespaces in a store | `/admin/datastore/{store}/namespace` |
| Backup groups | `/admin/datastore/{store}/groups` |
| Snapshots | `/admin/datastore/{store}/snapshots` |
| Datastore usage | `/status/datastore-usage` |
| Tasks (filter failed backups) | `/nodes/localhost/tasks` |

## Open questions (resolve in Hito 1 against the lab)

- **Disk fill date:** does PBS already provide an estimated-full date? Prefer it
  over computing our own. Check `/status/datastore-usage` fields.
- **Tasks of other users:** seeing other users' tasks may need more than
  `DatastoreAudit` — possibly `Audit` on `/system/tasks`. Find the **minimum**
  permission and document it here.
- **Verification state:** which field on snapshots carries verify state/time?
- **Namespaces:** confirm how snapshots/groups are scoped per namespace and how
  the root namespace is represented (empty string vs explicit name).

## Assumed shapes (unverified) used by the fake PBS

These are the exact response shapes `agent/internal/pbs` currently parses and
that `agent/internal/pbs/fakepbs` returns, so the two are internally consistent.
NONE of this is confirmed against a real PBS — treat every row as a thing to
check in the api-viewer / lab. Each is also marked `// TODO(verify)` at its
parse site in `agent/internal/pbs/api.go`.

All payloads are wrapped as `{"data": ...}`. All routes are under `/api2/json`.
Auth header sent: `Authorization: PBSAPIToken=<tokenID>:<tokenSecret>`.

| Route | Assumed response (array of objects) | Fields relied on |
|-------|-------------------------------------|------------------|
| `/admin/datastore` | datastores | `store` (name), `comment` |
| `/status/datastore-usage` | per-store usage | `store`, `used`, `total`, `avail` (bytes), `estimated-full-date` (unix s) |
| `/admin/datastore/{store}/namespace` | namespaces | `ns` (root = `""`) |
| `/admin/datastore/{store}/groups` | backup groups | `backup-type`, `backup-id`, `last-backup` (unix s), `backup-count` |
| `/admin/datastore/{store}/snapshots` | snapshots | `backup-type`, `backup-id`, `backup-time` (unix s), `size` (bytes), `verification` → `{state, upid}` |
| `/nodes/localhost/tasks` | tasks | `upid`, `worker_type`, `status`, `endtime` (unix s) |

Namespace scoping: non-root namespaces are passed as the query parameter
`?ns=<namespace>`; the root namespace sends no `ns` param. **Verify the param
name is `ns`.**

Specific things to confirm:

- **Datastore name field:** `store` vs `name` on `/admin/datastore`.
- **Usage fields:** names and that `used`/`total`/`avail` are bytes; whether
  `estimated-full-date` exists and whether it is unix seconds. Prefer PBS's own
  estimate over computing a fill date ourselves.
- **Group fields:** whether `last-backup` and `backup-count` exist under those
  names.
- **Snapshot time:** whether `backup-time` is unix seconds (code assumes int
  seconds, not RFC3339).
- **Verify state shape:** code assumes a nested `verification` object with
  `state`/`upid`; PBS might instead use a flat `verify-state` field.
- **Task type field:** `worker_type` vs `type`. Failed-backup filter in code is:
  `worker_type == "backup"` AND `endtime != 0` AND `status` is neither empty nor
  `"OK"`. Confirm PBS marks success as `"OK"` and that `endtime` is unset/0 while
  running.
- **Tasks of other users:** baseline `DatastoreAudit` may only show the token's
  own tasks; listing other users' failed backups may need broader permission
  (e.g. `Audit` on `/system/tasks`). Find the minimum role and the query params
  to filter to failed backup tasks server-side.
- **Node name in the tasks route:** the code calls `/nodes/localhost/tasks`, but
  a real PBS node is named after its hostname (e.g. `pbs01`), so `localhost` will
  likely 404. Confirm how to discover the node name (e.g. `GET /nodes`) and build
  the path from it.

## Verified facts

_(empty — fill as facts are confirmed against the lab PBS)_
