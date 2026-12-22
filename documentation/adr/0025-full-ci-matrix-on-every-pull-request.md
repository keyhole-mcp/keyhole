# 0025. Full CI matrix on every pull request, one required check

Status: Accepted, amended by 0028

## Context

0020 ran only the Linux legs on draft pull requests, because the repository was private and macOS minutes counted ten times against its Actions allowance. The repository is now public (0024), and standard GitHub-hosted runners, macOS included, are free in public repositories. The `main` ruleset now requires status checks. A draft run's checks would satisfy it before the macOS legs had run, since a check passes on the pull request's head commit whichever run reported it. The matrix jobs cannot be required by name, because a job the `changes` job skips reports as plain `test` or `release-build` instead of its matrix names.

## Decision

- Every CI run that changes code runs the full matrix: `test` on `ubuntu-latest` and `macos-latest`, and `release-build` on all four targets, on drafts as on ready pull requests and on `main`. CI no longer runs on `ready_for_review`.
- A last job, `ci-ok`, needs every other CI job, runs even when one failed, and fails unless each succeeded or was skipped. The `main` ruleset requires `ci-ok`, `govulncheck` and `dependency-review`.
- 0020's documentation-only skip of `test` and `release-build`, its comparison against the last release on `main`, and its concurrency group stay.

This amends 0020.

## Consequences

darwin failures, including the darwin/amd64 CGO cross-build, show on the first push of a pull request, and no pull request that changes code can merge before its macOS legs pass. The Free plan runs at most five macOS jobs at a time, and a run has up to three, so runs of two pull requests pushed together may queue. Larger runners stay billed even in public repositories, so CI uses only standard ones. A new job in `ci.yml` must be added to `ci-ok`'s `needs`, or a failure of it would not block merging. If the repository became private again, the macOS minutes would count against the allowance.
