# 0019. OAuth token write-back and recovery

Status: Accepted

## Context

A provider that rotates refresh tokens invalidates the old one when it issues a new one, so the store (0017) must receive every new token, and a restart presents whatever the store holds. 1Password is not always reachable: the app may be locked or closed, or the user may deny its prompt, and its authorization lapses after 10 minutes of inactivity. A 1Password prompt that appears with no user action teaches users to approve prompts. go-sdk refreshes tokens inside its transport, under its connection lock and with no request context, whenever it sends anything: a forwarded call and what go-sdk sends for it (stream resumption, cancellation), a list request, the session's DELETE on close, or a background stream it opens and reconnects on its own: the standalone GET stream for servers before protocol 2026-07-28, and the `subscriptions/listen` stream it opens at connect for 2026-07-28 servers when list-changed handlers are set. A rejected refresh token makes keyhole say the token may have been reused (0016); that must stay true across restarts, and must not happen when keyhole itself lost the newer token.

## Decision

- **No background streams.** OAuth servers connect with go-sdk's standalone GET stream disabled and without list-changed handlers, so go-sdk opens no `subscriptions/listen` stream either. Their list changes are not pushed; the mirror re-syncs on the next list request.
- **When keyhole may prompt.** Each endpoint counts the harness's MCP requests it is handling (list, call, get, read and their retries), from its middleware around backend acquisition and sync; the harness's listening streams and parked elicitations do not count. A store call that may need a new 1Password client, and so a prompt, runs only during `keyhole apply`, `keyhole auth logout`, a `keyhole prune` the user runs, or while that count is above zero, checked when the refresh happens and again when each write attempt starts. Everything else (timers, idle stop, start-up and hourly prune, `keyhole status`) uses only a client that already exists, never waits for one being created, and otherwise leaves the work queued. Nothing calls 1Password during the denial cooldown. Creating a client is bounded by `timeouts.approval`; once a client exists, store calls have a short timeout.
- **Loading.** A process loads a binding's stored token once, at its first use; reconnects and re-approvals within the process use the token in memory.
- **Binding state.** Each binding's record (0017) holds, besides the item id: `issued`, the newest generation the provider issued to keyhole; `redeeming`, the generation being sent to the token endpoint, if any; and `rejected`, set when the token endpoint rejected a refresh. Generations increase across sign-ins and are never reset; the stored content carries its generation `s` (both stores). Every change is written synchronously (temporary file, fsync, rename) under one per-binding lock, which is never held across a 1Password or keyring call and takes no lock other than the profile store's own. A sign-in sets `issued` to a new generation and clears `redeeming` and `rejected`.
- **Refresh.** keyhole wraps go-sdk's token source. Before redeeming generation `t` it records `redeeming = t`; if that write fails, it does not redeem and the request fails. Then:
  - a new refresh token: `issued = t + 1`, `redeeming` cleared, and the token goes to the binding's writer; the wrapper returns without any store call;
  - the same refresh token: `redeeming` cleared;
  - a rejection (`invalid_grant`): `rejected` set, `redeeming` cleared, and 0016's signed-out state.
- **Write-back.** The binding's single writer stores only the newest generation: it creates the item when the record has none and otherwise updates it, and before a retry re-reads the item and writes only if its generation is older. A token not yet stored is a pending write, shown in `status` and `apply` as `token_store: <store> (write pending since <time>)`, and retried at the next allowed moment and whenever an existing client works.
- **Restart.** On load, with the item at generation `s`:
  - `rejected`: the item is not used; the server shows 0016's `refresh token rejected (expired, revoked or reused); signed out` until the next sign-in.
  - `issued > s`: keyhole lost the newer token; the item is not used, and the server shows `sign-in required (stored token was out of date)`.
  - `redeeming = s`: the earlier process may have lost the outcome; the token is presented, and a rejection on this first redemption shows the same calm message.
  - otherwise the token is presented, and a rejection shows 0016's message.
- **Removal.** Deleting a binding (0017) closes its session, drops its pending writes, waits for a write in progress, deletes the item, then the record, so the writer cannot recreate it.
- **Keyring store.** The same rules apply; the keyring never prompts, so every moment is allowed.

## Consequences

The alarming message appears only when keyhole stored the token and something else used or revoked it, and it survives restarts. With a rotating provider, a write may prompt while the user's harness is waiting on a request to that server, including a long tool call, when 1Password's authorization has lapsed; providers that do not rotate refresh tokens cause no writes after sign-in. A rotation outside a request stays pending until the next request or `apply`, and a restart before that asks for a new sign-in with the calm message. Each refresh costs up to two synchronous writes to the profile store. OAuth servers lose pushed list changes. Whether 1Password closes its prompt when keyhole stops waiting is unknown; the spike's locked run measures it. The binding state is advisory and in the sandbox tier like the rest of the profile store: a same-user process can force a sign-in or soften one theft message by editing it. Each rotation adds an item version in 1Password.
