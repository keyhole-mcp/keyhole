# 0019. OAuth token write-back and recovery

Status: Accepted

## Context

A provider that rotates refresh tokens invalidates the old one when it issues a new one, so the store (0017) must receive every new token, and a restart presents whatever the store holds. 1Password is not always reachable: the app may be locked or closed, or the user may deny its prompt, and its authorization lapses after 10 minutes of inactivity. A 1Password prompt that appears with no user action teaches users to approve prompts. go-sdk refreshes tokens inside its transport, also for the standalone stream it reconnects on its own, under its connection lock and with no request context. A rejected refresh token makes keyhole say the token may have been reused (0016), which must not happen when keyhole itself lost the newer token.

## Decision

- **When keyhole may prompt.** A store call that may need a new 1Password client, and so a prompt, runs only during `keyhole apply`, `keyhole auth logout`, a `keyhole prune` the user runs, or while a request for that server is in flight on its endpoint. Everything else (timers, start-up and hourly prune, `keyhole status`, refreshes on go-sdk's own stream) uses only the cached client and otherwise leaves the work queued. Nothing calls 1Password during the denial cooldown. A call that creates a client is bounded by `timeouts.approval`, like a dialog, so a prompt is never abandoned while on screen; once a client exists, store calls have a short timeout.
- **Write-back.** keyhole wraps go-sdk's token source. When a refresh returns a different refresh token, the wrapper writes the `stale` marker below and hands the token, with the next generation number, to the binding's single writer, and returns; no 1Password or keyring call runs under go-sdk's lock. The stored content carries the generation, in both stores. The writer keeps only the newest generation, applies the prompt rule above, and before a retry re-reads the item and writes only if the stored generation is older. A token not yet stored is a pending write, shown in `status` and `apply` as `token_store: <store> (write pending since <time>)`. Pending writes and queued deletions are retried at the next allowed moment, and whenever the cached client works.
- **Markers.** The profile store's record for a binding (0017) carries a marker, written synchronously (temporary file, fsync, rename):
  - `rotating g`: written before keyhole redeems a stored token of generation `g`;
  - `stale g`: the provider issued a newer token than the stored generation `g`, and it is not stored yet;
  - cleared when the newest generation is stored.
- **Restart.** Only a marker left by an earlier process decides how a rejection is reported, and only for the first redemption of the loaded token; markers the current process writes never change its messages. On load:
  - The item holds a newer generation than the marker names: treated as no marker (the earlier process stored it but did not clear the marker).
  - `stale g`, item still at `g`: the token is not presented; the server shows `sign-in required (stored token was out of date)`.
  - `rotating g`, item still at `g`: the token is presented; if the provider rejects it, the server shows the same message.
  - No marker: a rejection shows 0016's `refresh token rejected (expired, revoked or reused); signed out`.
- **Keyring store.** The same rules apply, with the generation in the item's content; the keyring never prompts, so every moment is allowed.

## Consequences

The alarming message appears only when keyhole stored the token and something else used or revoked it. With a rotating provider, a write may prompt during a request when 1Password's authorization has lapsed; providers that do not rotate refresh tokens cause no writes after sign-in. A rotation on go-sdk's own stream stays pending until a request or `apply`, and a restart before that asks for a new sign-in with the calm message. Markers are advisory and in the sandbox tier like the rest of the profile store: a same-user process can force a sign-in by writing `stale`, or soften one theft message by writing `rotating`. Each rotation adds an item version in 1Password.
