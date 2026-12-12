# 0001. SemVer via semantic-release, Conventional Commits and git hooks

Status: Accepted; release-build mechanism superseded by 0004, release action by 0015

## Context

Version numbers, tags and changelogs edited by hand drift and cost review time. The project is developed largely by agents, which need mechanical, checkable rules.

## Decision

- Commits follow Conventional Commits. `fix`/`perf` bump the patch, `feat` the minor, and `!` or `BREAKING CHANGE` the major version.
- semantic-release (via `cycjimmy/semantic-release-action`, conventionalcommits preset) runs after CI succeeds on `main`. It creates the tag and the GitHub Release, whose notes are the version history. No changelog file exists.
- GoReleaser builds the tagged release and injects the version with ldflags.
- `.githooks/` (POSIX sh, enabled with `make setup`) enforces the commit format and runs gofmt, `go vet` and `go test -short` before each commit. CI repeats these checks and lints every commit subject on pull requests.
- Versions, tags and changelogs are never edited by hand, and hooks are never bypassed.

## Consequences

Releases need no manual steps. Contributors must write conventional commit messages, and a commit's type decides the release level. Squash-merge titles must also be conventional.
