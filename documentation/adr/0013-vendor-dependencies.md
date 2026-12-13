# 0013. Vendor Go dependencies

Status: Accepted

## Context

keyhole handles secrets, so its dependency set is part of the trust boundary. Builds should be reproducible and possible offline, and a dependency change should be visible and reviewable in a diff rather than hidden behind a version bump in `go.mod`. The 1Password SDK also embeds a WebAssembly core (`//go:embed`), which a module-cache build fetches implicitly.

## Decision

Dependencies are vendored with `go mod vendor` and `vendor/` is committed, including `vendor/modules.txt`. Go uses `-mod=vendor` automatically, so local, CI and release builds use the vendored tree. `make vendor` runs `go mod tidy && go mod vendor`. CI runs `go mod tidy -diff` and `go mod vendor`, then fails if `vendor/`, `go.mod` or `go.sum` change. `vendor/` is excluded from gofmt, the commit hook and link checks, and marked `linguist-generated` in `.gitattributes`. It is never edited by hand.

## Consequences

The repository is larger, mainly because of the SDK's wasm blob. Every dependency bump produces a vendor diff that reviewers can inspect. Builds need no network access to fetch modules. Contributors must run `make vendor` after changing `go.mod`; CI catches omissions.
