# 0001. SemVer via semantic-release, Conventional Commits and git hooks

Status: Accepted

## Context

Version numbers, tags and changelogs edited by hand drift and cost review time. The project is developed largely by agents, which need mechanical, checkable rules.

## Decision

- Commits follow Conventional Commits. `fix`/`perf` bump the patch, `feat` the minor, and `!` or `BREAKING CHANGE` the major version.
- semantic-release (conventionalcommits preset) runs after CI succeeds on `main`. It creates the tag and the GitHub Release, whose notes are the version history. No changelog file exists. How its tooling is pinned and run is in ADR 0015.
- Release binaries are built from the tag with the version injected via ldflags (ADR 0004).
- `.githooks/` (POSIX sh, enabled with `make setup`) enforces the commit format and runs gofmt, `go vet` and `go test -short` before each commit. CI repeats these checks and lints every commit subject on pull requests.
- Versions, tags and changelogs are never edited by hand, and hooks are never bypassed.

## Consequences

Releases need no manual steps. Contributors must write conventional commit messages, and a commit's type decides the release level. Squash-merge titles must also be conventional.
