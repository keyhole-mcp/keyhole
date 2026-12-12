# 0003: Pluggable providers; native 1Password integration

Status: Accepted

## Context

keyhole must read secrets from password managers without writing them to disk. 1Password is the recommended source, including its Environments feature. There is no official bridge from 1Password to the OS keyring: Linux has only community Secret Service shims, and macOS has nothing. The keyring provider also cannot protect against an agent without a sandbox, while 1Password's per-app authorization can.

## Decision

- Providers are pluggable: each lives in its own package under `internal/secrets/` and registers a scheme factory with `secrets.Register`. A factory returns no provider when the config disables it.
- 1Password is integrated natively through the official Go SDK (`onepassword-sdk-go`), not through the OS keyring. The package registers `op` (vault items via `Secrets().Resolve`) and `op-env` (single variables via `Environments().GetSecret`, whole Environments for `envFrom` via `ListSecrets`). Both always pass `reveal=true`. The deprecated `GetVariables` (removed 2027-01-20) is never used.
- Auth is desktop-app integration by default; a service-account token is optional and is fetched from the keyring through an injected `TokenLookup`, which avoids an import cycle.
- The SDK client is created lazily on first use and a failed creation is retried, so the daemon starts while 1Password is locked.
- The SDK exposes no typed "not found" error, so SDK errors are wrapped as-is rather than mapped to `secrets.ErrNotFound`.
- CGO: the SDK's desktop-app auth requires CGO. With `CGO_ENABLED=0` the module still compiles for linux and darwin, but `WithDesktopAppIntegration` returns an error at runtime ("requires CGO to cross-compile"). Releases therefore build each OS natively with `CGO_ENABLED=1` (`.goreleaser.yaml` has one build per OS, run with `--split` on native runners).

## Consequences

- Adding another manager means adding one package.
- 1Password unit tests use a fake API; the real SDK wrapper is covered only by a `manual`-tagged test.
- Release builds need native runners per OS (and a C toolchain for linux/arm64); a `CGO_ENABLED=0` binary supports only service-account auth.
