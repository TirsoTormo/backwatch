# Contributing to Backwatch

Thanks for your interest in improving Backwatch. This guide covers the dev setup,
tests, commit style, and PR flow.

## Ground rules

- Be respectful — see [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md).
- Never commit secrets. Only `*.example` config files belong in the repo.
- Report security issues privately via [SECURITY.md](SECURITY.md), not in issues or PRs.
- The product name, repo, binaries, and images must not contain "Proxmox". Describe
  it as "for Proxmox Backup Server".

## Development setup

You need **Go 1.27+** and (optionally) Docker.

```bash
git clone https://github.com/TirsoTormo/backwatch.git
cd backwatch

go build ./...
go vet ./...
go test ./...
```

Run the binaries locally:

```bash
go run ./server/cmd/backwatch-server version
go run ./agent/cmd/backwatch-agent version
```

The agent can run against the in-repo **fake PBS** (`agent/internal/pbs/fakepbs`)
so you don't need a real PBS to develop most features.

## Repo layout and the import rule

```
agent/    MIT    — agent binary. May import shared/ and stdlib ONLY. Never server/.
server/   AGPL   — server + htmx dashboard. May import shared/.
shared/   MIT    — report schema and shared types.
deploy/          — docker-compose, Dockerfiles, *.example configs.
docs/            — spec, PBS API notes, design docs.
```

The agent must stay MIT-clean: it may depend only on `shared/` (MIT) and the Go
standard library. A PR that makes `agent/` import `server/` will be rejected.

## Tests

- `go test ./...` must pass before you open a PR.
- New behaviour needs tests. We favour table tests and, for anything that detects
  a failure, a test that fails if the detection regresses.
- Keep secrets out of test output; notifier tests assert that no token leaks into errors.
- A report must never carry paths or backup contents — metadata only. Tests guard this.

## Commit style

We use [Conventional Commits](https://www.conventionalcommits.org/):

```
feat(server/notify): add ntfy notifier
fix(release): correct GHCR owner typo
docs(readme): add configuration table
test(rules): cover disk fill-date projection
chore: bump CI Go version
```

Keep commits small and focused; each should build and pass tests on its own.

## Pull request flow

1. Fork the repo and create a feature branch off `main`.
2. Make your change with tests; run `gofmt -l .`, `go vet ./...`, and `go test ./...`.
3. Open a PR against `main` and fill in the PR template.
4. CI must be green. A maintainer will review; address feedback and we'll merge.

## Verifying against a real PBS

Some PBS API fields are marked `// TODO(verify)` because they were built against
the fake PBS. If you have a real PBS, confirming these (and noting the result in
`docs/pbs-api-notes.md`) is one of the most valuable contributions you can make.
Never invent PBS routes or fields — verify in the api-viewer or mark them `TODO(verify)`.
