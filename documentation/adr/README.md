# Architecture Decision Records

ADRs use the format in [0000-template.md](0000-template.md). They are never rewritten, only superseded.

| ADR | Title | Status |
| --- | --- | --- |
| [0001](0001-semver-via-semantic-release.md) | SemVer via semantic-release, Conventional Commits and git hooks | Accepted; release-build mechanism superseded by 0004, release action by 0015 |
| [0002](0002-explicit-scheme-references.md) | Explicit scheme references, no bare variables | Accepted |
| [0003](0003-pluggable-providers-native-1password.md) | Pluggable providers; native 1Password integration | Accepted |
| [0004](0004-release-builds-native-cgo.md) | Release builds on native runners with CGO | Accepted |
| [0005](0005-threat-model-and-approval-gate.md) | Threat model tiers and the GUI approval gate | Accepted |
| [0006](0006-approvals-in-memory-only.md) | Approvals held in memory only | Accepted |
| [0007](0007-protocol-aware-proxy.md) | Protocol-aware proxy with elicitation translation | Accepted |
| [0008](0008-per-profile-endpoints.md) | Per-profile endpoints, bearer token, Host/Origin checks, dual handler routing | Accepted |
| [0009](0009-client-daemon-control-socket.md) | Single-binary client and daemon over a peer-checked Unix socket | Accepted |
| [0010](0010-lazy-start-and-prune.md) | Lazy backend start and profile pruning | Accepted |
| [0011](0011-harness-emitters.md) | Harness emitters: merge, gitignore, foreign-entry protection | Accepted |
| [0012](0012-approve-every-local-server.md) | Approve every local server, with or without secret references | Accepted |
| [0013](0013-harden-daemon-memory.md) | Harden daemon memory: non-dumpable, deny attach, no core dumps | Accepted |
| [0014](0014-vendor-dependencies.md) | Vendor Go dependencies | Accepted |
| [0015](0015-pinned-ci-supply-chain.md) | Pinned CI supply chain: SHA-pinned actions, lockfile-pinned release tooling, toolchain directive | Accepted |
