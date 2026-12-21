# 0014. Pinned CI supply chain: SHA-pinned actions, lockfile-pinned release tooling, toolchain directive

Status: Accepted, amended by 0024

## Context

The release workflow holds a token that can push tags and publish releases, so every action and package it runs is part of keyhole's trust boundary. Tags of third-party actions can be moved. Wrapper actions for semantic-release, such as `cycjimmy/semantic-release-action` (maintained by a single individual), install semantic-release and its plugins from npm at run time at their latest versions, so pinning the action does not pin what it executes. Go's `go` directive also carried a patch version, mixing the language version with the toolchain choice.

## Decision

- Every GitHub Action is referenced by the full commit SHA of its newest release, with the version in a trailing comment. Official `actions/*` actions are preferred.
- semantic-release runs without a wrapper, with pnpm: `pnpm/action-setup` installs the pnpm version from `packageManager` in `release/package.json` (version plus sha512 hash), `actions/setup-node` the Node version from `release/.nvmrc`, and `pnpm install --frozen-lockfile` installs semantic-release and its plugins at the exact versions in `release/pnpm-lock.yaml`. `engines` pins Node and pnpm to exact versions and `engineStrict` makes any mismatch fail. `@semantic-release/exec`, listed before `@semantic-release/github`, writes the released version to the job outputs in the success step, and the build job runs whenever that output is set, even if a later success plugin fails the release job. The build job does not restore a Go build cache. Node is used only for this; keyhole's build and tests need only Go.
- The release job gets `issues: write` and `pull-requests: write` in addition to `contents: write`, for the GitHub plugin's release comments.
- `go.mod` states the language version as major.minor (`go 1.27`) and the exact toolchain in a `toolchain` directive, which setup-go uses.

## Consequences

- Action and tool updates are explicit commits that show the new SHA or lockfile diff; nothing changes silently between runs.
- Updates are manual: each bump needs the SHA resolved and, across major versions, the release notes read (AGENTS.md describes how).
