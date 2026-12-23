# Architecture Decision Records

ADRs use the format in [0000-template.md](0000-template.md). Once an ADR is on `main` it is never rewritten, only superseded (`Superseded by NNNN`) or, when a later ADR changes part of it, marked `Accepted, amended by NNNN` in its Status line and the index; an ADR that exists only on an unmerged branch is edited in place.

| ADR | Title | Status |
| --- | --- | --- |
| [0001](0001-semver-via-semantic-release.md) | SemVer via semantic-release, Conventional Commits and git hooks | Accepted |
| [0002](0002-explicit-scheme-references.md) | Explicit scheme references, no bare variables | Accepted |
| [0003](0003-pluggable-providers-native-1password.md) | Pluggable providers; native 1Password integration | Accepted |
| [0004](0004-release-builds-native-cgo.md) | Release builds on native runners with CGO | Accepted, amended by [0018](0018-draft-first-immutable-releases.md), [0020](0020-ci-minute-budget.md), [0023](0023-linux-packages-with-nfpm.md), [0028](0028-one-macos-job-and-runner-reruns.md) |
| [0005](0005-threat-model-and-approval-gate.md) | Threat model tiers and the GUI approval gate | Accepted, amended by [0016](0016-oauth-sign-in-through-approval-gate.md), [0027](0027-approval-dialog-markup.md) |
| [0006](0006-approvals-in-memory-only.md) | Approvals held in memory only | Accepted |
| [0007](0007-protocol-aware-proxy.md) | Protocol-aware proxy with elicitation translation | Accepted |
| [0008](0008-per-profile-endpoints.md) | Per-profile endpoints, bearer token, Host/Origin checks, dual handler routing | Accepted |
| [0009](0009-client-daemon-control-socket.md) | Single-binary client and daemon over a peer-checked Unix socket | Accepted |
| [0010](0010-lazy-start-and-prune.md) | Lazy backend start and profile pruning | Accepted, amended by [0016](0016-oauth-sign-in-through-approval-gate.md) |
| [0011](0011-harness-emitters.md) | Harness emitters: merge, gitignore, foreign-entry protection | Accepted, amended by [0029](0029-several-harnesses-and-detection.md) |
| [0012](0012-harden-daemon-memory.md) | Harden daemon memory: non-dumpable, deny attach, no core dumps | Accepted |
| [0013](0013-vendor-dependencies.md) | Vendor Go dependencies | Accepted |
| [0014](0014-pinned-ci-supply-chain.md) | Pinned CI supply chain: SHA-pinned actions, lockfile-pinned release tooling, toolchain directive | Accepted, amended by [0024](0024-public-repository-supply-chain.md) |
| [0015](0015-oauth-client-for-remote-servers.md) | OAuth client for remote servers | Accepted |
| [0016](0016-oauth-sign-in-through-approval-gate.md) | OAuth sign-in through the approval gate | Accepted, amended by [0019](0019-oauth-token-write-back-and-recovery.md) |
| [0017](0017-oauth-refresh-tokens-in-1password.md) | OAuth refresh tokens in 1Password | Accepted |
| [0018](0018-draft-first-immutable-releases.md) | Draft-first releases for immutable GitHub Releases | Accepted, amended by [0023](0023-linux-packages-with-nfpm.md) |
| [0019](0019-oauth-token-write-back-and-recovery.md) | OAuth token write-back and recovery | Accepted |
| [0020](0020-ci-minute-budget.md) | CI minute budget: macOS on ready pull requests, builds only for code | Accepted, amended by [0025](0025-full-ci-matrix-on-every-pull-request.md) |
| [0021](0021-built-in-keyhole-server.md) | Built-in keyhole MCP server | Accepted |
| [0022](0022-built-in-status-tool.md) | Built-in status tool | Accepted |
| [0023](0023-linux-packages-with-nfpm.md) | Linux .deb and .rpm packages built with nfpm | Accepted, amended by [0024](0024-public-repository-supply-chain.md) |
| [0024](0024-public-repository-supply-chain.md) | Public repository: Apache-2.0, shipped third-party licenses, automated supply-chain checks | Accepted |
| [0025](0025-full-ci-matrix-on-every-pull-request.md) | Full CI matrix on every pull request, one required check | Accepted, amended by [0028](0028-one-macos-job-and-runner-reruns.md) |
| [0026](0026-desktop-notifications-for-security-events.md) | Desktop notifications for security events | Accepted |
| [0027](0027-approval-dialog-markup.md) | Approval dialog rendered with escaped markup | Accepted |
| [0028](0028-one-macos-job-and-runner-reruns.md) | One macOS job per CI run, automatic re-runs when no runner is free | Accepted |
| [0029](0029-several-harnesses-and-detection.md) | Several harnesses per project, found by detection | Accepted |
