# 0017. OAuth refresh tokens in the OS keyring

Status: Proposed

## Context

OAuth tokens held only in daemon memory are lost on every restart, which forces a browser sign-in (0016) after every reboot or upgrade and makes OAuth servers impractical. Persisting them moves a long-lived credential out of hardened daemon memory (0012) into a store that same-user processes can reach, and is an exception to "secrets are never written to disk".

## Decision

- Access tokens stay in memory. Daemon config `[oauth] token_store` selects where refresh tokens live: `"keyring"` (default) or `"memory"`. Where no keyring is available, storage falls back to memory: the daemon logs a warning, `keyhole status` shows `token_store: memory (keyring unavailable)`, and `keyhole apply` prints the same line for every OAuth server.
- With `"keyring"`, the refresh token, the granted scopes, the issuer and any dynamically registered client are stored as one OS keyring item under service `keyhole-oauth`. The `keyring` reference scheme reads only service `keyhole`, so a spec cannot pass a stored token to a backend. That separation does not protect against other processes.
- The account is `<profile>/<server>/<binding>`, where binding hashes the server URL, issuer, client ID and scopes, so a changed spec never reuses a token.
- A rotated refresh token is written back before the new access token is used. If the write fails, keyhole keeps the new token in memory, retries at the next rotation, logs a warning and shows `token_store: memory (keyring write failed)` in `status`. A restart in that state presents the old token, which a provider with reuse detection rejects (0016).
- Items are deleted on logout, on server removal, on spec change and on profile prune. A failed deletion is recorded by account name only in a retry list at the level of the profile store, outside any profile record, and retried at every start and prune.
- Approvals stay in memory (0006): after a restart the gate asks again, but a stored token skips the browser.
- A loaded item whose issuer differs from the spec's or the pinned one is discarded and deleted. The daemon logs a warning, and `keyhole status` and `keyhole apply` show the server as `stored token discarded: issuer mismatch` until the next sign-in.
- When the provider names the signed-in account (`sub`, `email` or `preferred_username` from an `id_token` or a JWT access token issued by the expected issuer), `keyhole apply` prints it per server (`signed in as <account>`) and `keyhole status` lists it; otherwise both print `account unknown`. A replaced token is visible there to a user who reads the account. Nothing prevents or flags the replacement.

## Consequences

One browser sign-in per profile and server lasts until the provider revokes the token or the spec changes. Refresh tokens are encrypted at rest with the login keyring's password. go-keyring cannot list items, so if keyhole's state directory is lost, its stored items are orphaned until the user deletes them with the keyring's own tools or the provider expires them. The AGENTS.md rule "Secrets are never written to disk" gains this exception, and the token store joins the allowed plaintext places in AGENTS.md and `architecture.md`.

Stored refresh tokens are in the sandbox tier of 0005, like `${keyring:…}` values and the 1Password service-account token. Without a sandbox, any same-user process can read them while the keyring is unlocked. That is usually the whole session: Secret Service has no per-app access control, and on macOS the go-keyring library stores items through `/usr/bin/security`, which any process can run (issue #6). A thief can use a refresh token from anywhere until it is revoked. For a confidential client the thief also needs the client secret from 1Password; a public client has no such second factor. A same-user process can also replace the item with a token for another account, which shows only as a different account in `apply` and `status` output. Users who run unsandboxed agents should set `token_store = "memory"`; the docs recommend a sandbox that denies the agent `org.freedesktop.secrets` on the session bus.
