<!-- Thanks for contributing! Keep PRs small and focused. -->

## What and why

<!-- What does this change, and why? Link any related issue: "Closes #123". -->

## How was it tested?

<!-- Commands run, new tests added, manual steps. -->

## Checklist

- [ ] `gofmt -l .` is clean, `go vet ./...` and `go test ./...` pass
- [ ] New behaviour has tests
- [ ] Commits follow [Conventional Commits](https://www.conventionalcommits.org/)
- [ ] No secrets committed; only `*.example` configs
- [ ] `agent/` still imports only `shared/` + stdlib (no `server/`)
- [ ] Docs updated if behaviour or config changed
- [ ] Any unverified PBS API field is marked `// TODO(verify)`
