# 0019. OAuth token write-back and recovery

Status: Accepted

## Context

A provider that rotates refresh tokens invalidates the old one when it issues a new one, so the store (0017) must receive every new token, and a restart presents whatever the store holds. 1Password is not always reachable: the app may be locked or closed, or the user may deny its prompt, and its authorization lapses after 10 minutes of inactivity. A 1Password prompt that appears with no user action teaches users to approve prompts. go-sdk refreshes tokens inside its transport, under its connection lock and with no request context, whenever it sends anything: a forwarded call, a list request, the session's DELETE on close, or a background stream it opens and reconnects on its own: the standalone GET stream for servers before protocol 2026-07-28, and the `subscriptions/listen` stream it opens at connect for 2026-07-28 servers when list-changed handlers are set. A rejected refresh token makes keyhole say the token may have been reused (0016), which must not happen when keyhole itself lost the newer token.

## Decision

- **No background streams.** OAuth servers connect with go-sdk's standalone GET stream disabled and without list-changed handlers, so go-sdk opens no `subscriptions/listen` stream either, and tokens are refreshed only when keyhole sends something. Their list changes are not pushed; the mirror re-syncs on the next list request.
- **When keyhole may prompt.** Each endpoint counts the downstream HTTP requests it is serving; parked elicitations do not count. A store call that may need a new 1Password client, and so a prompt, runs only during `keyhole apply`, `keyhole auth logout`, a `keyhole prune` the user runs, the stored-token load that runs on a request's context, or a write whose refresh happened while that count was above zero. Everything else (timers, idle stop, start-up and hourly prune, `keyhole status`) uses only a client that already exists, never waits for one being created, and otherwise leaves the work queued. Nothing calls 1Password during the denial cooldown. Creating a client is bounded by `timeouts.approval`; once a client exists, store calls have a short timeout.
- **Generations.** Each binding has a generation counter that increases across sign-ins and is never reset, kept in the binding's record and in the stored content (both stores). One per-binding lock covers the record's marker and its issued and stored generations; it is never held across a 1Password or keyring call, and marker writes take no other lock than the profile store's own.
- **Write-back.** keyhole wraps go-sdk's token source. When a refresh returns a different refresh token, the wrapper assigns the next generation `n`, records marker `stale n` and whether the write may prompt, hands the token to the binding's single writer and returns; no store call runs under go-sdk's lock. The writer stores only the newest generation and, before a retry, re-reads the item and writes only if the stored generation is older. After storing `g` it clears the marker if `g` is the newest issued generation, and otherwise leaves `stale` at the newest. A token not yet stored is a pending write, shown in `status` and `apply` as `token_store: <store> (write pending since <time>)`, and retried at the next allowed moment and whenever an existing client works.
- **Markers.** Written synchronously (temporary file, fsync, rename) in the binding's record:
  - `rotating g`: before keyhole redeems a stored token of generation `g`. If this write fails, keyhole does not redeem; the request fails and is retried later.
  - `stale n`: generation `n` was issued and is not stored yet. If this write fails, the token is still used and the write stays pending; the daemon logs a warning.
  - cleared once the newest issued generation is stored.
- **Restart.** Only a marker left by an earlier process decides how a rejection is reported, and only for the first redemption of the loaded token; markers the current process writes never change its messages. On load, with the item at generation `s`:
  - `rotating g` with `g < s`, or `stale n` with `n <= s`: treated as no marker (the earlier process stored a newer token but did not clear the marker).
  - `stale n` with `n > s`: the token is not presented; the server shows `sign-in required (stored token was out of date)`.
  - `rotating g` with `g = s`: the token is presented; if the provider rejects it, the server shows the same message.
  - No marker: a rejection shows 0016's `refresh token rejected (expired, revoked or reused); signed out`.
- **Removal.** Deleting a binding (0017) closes its session first, then drops its pending writes, then deletes the item, so a refresh during the session's DELETE cannot re-create the item.
- **Keyring store.** The same rules apply; the keyring never prompts, so every moment is allowed.

## Consequences

The alarming message appears only when keyhole stored the token and something else used or revoked it. With a rotating provider, a write may prompt while the user's harness is waiting on a request to that server, including a long tool call, when 1Password's authorization has lapsed; providers that do not rotate refresh tokens cause no writes after sign-in. A rotation outside a request stays pending until the next request or `apply`, and a restart before that asks for a new sign-in with the calm message. OAuth servers lose pushed list changes. Whether 1Password closes its prompt when keyhole stops waiting is unknown; the spike measures it. Markers are advisory and in the sandbox tier like the rest of the profile store: a same-user process can force a sign-in by writing `stale`, or soften one theft message by writing `rotating`. Each rotation adds an item version in 1Password.
