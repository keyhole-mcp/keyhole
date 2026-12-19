# 0019. OAuth token write-back and recovery

Status: Accepted

## Context

A provider that rotates refresh tokens invalidates the old one when it issues a new one, so the store (0017) must receive every new token, and a restart presents whatever the store holds. 1Password is not always reachable: the app may be locked or closed, or the user may deny its prompt, and its authorization lapses after 10 minutes of inactivity. A 1Password prompt that appears with no user action teaches users to approve prompts. A rejected refresh token makes keyhole say the token may have been reused (0016), which must not happen when keyhole itself lost the newer token.

## Decision

- **When keyhole may prompt.** A store call that may need a new 1Password client, and so a prompt, runs only inside a user or harness action: `keyhole apply`, `keyhole auth logout`, `keyhole prune` run by the user, and the request that loads, refreshes or rotates a server's token, the same moment a lazy `op://` resolution may prompt today. Timers, the hourly and start-up prune, and `keyhole status` use only the cached client and never create one; without it they leave work queued, and `status` shows orphans as `not checked`. Nothing calls 1Password during the denial cooldown.
- **Write-back.** keyhole writes only when the provider returned a different refresh token. It writes before the new access token is used, with a short timeout. One writer per binding; each token carries a generation number, a write is skipped if a newer generation exists, and only the newest is stored. On failure the token stays in memory as a pending write, and `status` and `apply` show `token_store: <store> (write pending since <time>)`. Pending writes and queued deletions are retried at the next allowed moment, and opportunistically whenever the cached client works.
- **Markers.** The profile store's record for a binding (0017) carries a marker, written synchronously (temporary file, fsync, rename) before the token request it describes:
  - `rotating v`: written before keyhole redeems the stored token of item version `v`;
  - `stale v`: the provider issued a new token but it could not be stored;
  - cleared when the newest token is stored, recording the new item version.
- **Restart.** Only a marker left by an earlier process decides how a rejection is reported; markers the current process writes never change its messages. On load:
  - `stale v` and the item still at version `v`: the item is not presented; the server shows `sign-in required (stored token was out of date)`.
  - `stale v` and a newer item version: the newer token is presented normally (the process stored it but crashed before clearing the marker).
  - `rotating v`: the token is presented; if the provider rejects it, the server shows `sign-in required (stored token was out of date)`.
  - No marker: a rejection shows 0016's `refresh token rejected (expired, revoked or reused); signed out`.
- **Keyring store.** The same rules apply; the keyring never prompts, so every moment is allowed.

## Consequences

The alarming message appears only when keyhole stored the token and something else used or revoked it. With a rotating provider, a write may prompt during a request when 1Password's authorization has lapsed; providers that do not rotate refresh tokens cause no writes after sign-in. A restart while a write is pending asks for a new sign-in, with the calm message. Markers are advisory and in the sandbox tier like the rest of the profile store: a same-user process can force a sign-in by writing `stale`, or soften one theft message by writing `rotating`. Each rotation adds an item version in 1Password.
