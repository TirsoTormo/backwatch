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

## Verified facts

_(empty — fill as facts are confirmed against the lab PBS)_
