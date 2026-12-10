# Changelog

All notable changes to this project are documented here.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added
- Alert channels: **ntfy**, **Discord**, **generic webhook**, and **Resend**,
  alongside the existing Telegram and SMTP email channels.
- Server-side **projected datastore fill date**: a `disk_samples` time series and
  a least-squares projection drive the `disk_horizon` alert, since PBS provides
  no estimate.
- Community docs: `CONTRIBUTING.md`, `CODE_OF_CONDUCT.md`, `SECURITY.md`,
  issue/PR templates, and this changelog.

## [0.1.0] - 2026-12-10

First self-hostable release. Covers the core monitor end to end.

### Added
- **Agent**: reads the PBS API read-only with pinned-fingerprint TLS, respects
  namespaces, learns each group's cadence, and emits a metadata-only report every
  5 minutes over outbound HTTPS. Single static binary for linux/amd64 and arm64.
- **Server**: authenticated report ingest, SQLite storage (incl. last report time
  per agent), the rule engine (OK/LATE/FAILED, failed PBS tasks, verification,
  disk usage, size-drop and mass-deletion anomalies), and a password-gated htmx
  dashboard.
- **Alerting**: state machine with fire/remind/recover, a "can't read PBS" alert,
  Telegram and SMTP email channels, and a weekly summary digest.
- **Packaging**: multi-stage Dockerfiles, a self-hosted `docker compose` stack,
  multi-arch GHCR images, and a GitHub Actions release workflow publishing images
  and binaries on `v*` tags.

[Unreleased]: https://github.com/TirsoTormo/backwatch/compare/v0.1.0...HEAD
[0.1.0]: https://github.com/TirsoTormo/backwatch/releases/tag/v0.1.0
