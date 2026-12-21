# 0020. CI minute budget: macOS on ready pull requests, builds only for code

Status: Accepted, amended by 0025

## Context

The repository is private on GitHub Free, whose Actions allowance is 2,000 Linux-equivalent minutes a month, and macOS minutes count ten times. CI ran two macOS legs of `test` and two of `release-build` on every push to every pull request (0004), about 40 of the roughly 46 minutes a run costs (estimates; jobs are billed in whole minutes), and drafts get many pushes during review. In December 2026 GitHub stopped starting any job, including on `main`, with a billing error (most likely the allowance was used up), so neither CI nor a release could run.

## Decision

- On a draft pull request, CI runs only the Linux legs: `test` on `ubuntu-latest`, and `release-build` for linux/amd64 and linux/arm64. The matrices are chosen with `fromJSON` on `github.event.pull_request.draft`.
- CI also runs on `ready_for_review`, so marking a pull request ready runs the full matrix, macOS legs included. Ready pull requests and pushes to `main` that change code run the full matrix, which the release workflow still requires.
- `test` and `release-build` run only when the push changes something other than documentation (Markdown files and `documentation/`), compared against the pull request's base or, on `main`, the newest `vX.Y.Z` tag the pushed commit contains (no tag, or a failing diff, counts as code); a first job decides this and also lints the pull request's commit messages. The link check always runs. A skipped job counts as passed, so a push to `main` that changes only documentation since the last release completes CI without the build; one that follows unreleased code changes, even a failed or still-running one, runs everything before semantic-release can release them.
- Runs of the same pull request share a concurrency group, and a newer push cancels the older run. Pushes to `main` are never cancelled.

This amends 0004, whose CI ran all four release-build legs on every pull request and push.

## Consequences

A draft costs about 6 minutes a push instead of about 46, and a docs-only pull request about 2. On `main` a docs-only push saves only when nothing but documentation changed since the last release: after commits that make no release (`ci`, `chore`, `refactor`), every push to `main` runs the full matrix until the next release. darwin build and test failures, including the darwin/amd64 CGO cross-build, first show when the pull request is marked ready, and a fix pushed then runs the macOS legs again. Without branch protection (not available on this plan), nothing stops a merge before that run finishes: the reviewer and the operator check it, as AGENTS.md says. A throwaway `ci/<topic>` check on a macOS runner still costs ten times its minutes.
