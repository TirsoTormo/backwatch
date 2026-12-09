# Decisions

Open technical decisions resolved pragmatically for v1. Each is a **(proposal)**
and may be revisited. Closed product decisions live in CLAUDE.md and must not be
changed without the owner's approval.

## Open decisions (resolved)

| Topic | Decision | One-line rationale |
|-------|----------|--------------------|
| SQLite driver | `modernc.org/sqlite` (proposal) | Pure-Go, no CGO → trivial static cross-compile for arm64 / Raspberry Pi. |
| Config format | YAML (proposal) | Familiar to the homelab/selfhosted audience; env vars override file values. |
| Logging | stdlib `log/slog` (proposal) | No dependency; structured JSON or text output; easy secret redaction. |
| HTTP router | stdlib `net/http` + `ServeMux` (proposal) | Go 1.22+ method/pattern routing is enough; avoids a framework dependency. |
| Migrations | embedded SQL via `embed` + a `schema_version` row (proposal) | Simple, dependency-free, reviewable. |
| Module layout | single Go module, per-directory LICENSE files (proposal) | Simplest build/CI; agent stays MIT-clean by only importing `shared/` + stdlib. |
| Module path | `github.com/TirsoTormo/backwatch` | Real owner/repo path. |

## Dependency ledger

Every third-party dependency must be listed here with a one-line justification.

| Dependency | Used by | Why |
|------------|---------|-----|
| gopkg.in/yaml.v3 | agent/server | parse YAML config |
| modernc.org/sqlite | server | pure-Go SQLite driver, no CGO, cross-compiles to arm64 |

## Proposed default thresholds (configurable)

These are not in the product spec; they are reasonable defaults, all overridable.

| Setting | Default (proposal) |
|---------|--------------------|
| Cadence margin | 5m |
| Verification staleness | 7 days |
| Disk fill horizon alert | 14 days or usage > 90% |
| Mass-deletion threshold | > 10 snapshots or > 50% of a group between two reports |
| Size anomaly | newest snapshot ≥ 50% smaller than recent median |
| Alert reminder while bad | every 24h |
| Agent poll interval | 5m (closed decision) |
