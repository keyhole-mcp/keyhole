# 0022. Built-in status tool

Status: Accepted

## Context

An agent whose call to a project server fails gets an opaque error: it cannot tell a pending or denied approval from a missing provider, a command not on the daemon's PATH or a crashed backend, so it guesses or retries, and a retry may show the user another dialog. `keyhole status` needs the control socket, which a sandbox may block, shows every project, and does not say what to do next. The built-in `keyhole` server (ADR 0021) is already reachable with the profile's endpoint token.

## Decision

- The built-in server gets a read-only `status` tool. For the calling profile only, it reports the daemon version, the enabled schemes and their config table names, `approval.headless`, the project directory and the last apply, and per server its kind, sharing, reference strings, running and last use, and one state with a message and the next step for the agent or the user.
- The states, first match wins: `name conflict`, `provider missing`, `failing` (the approval request cannot be built), `waiting for approval`, `auto-denied`, `denied`, `failing` (the last start or the running backend failed), `needs approval`, `ready`. `needs approval` is the normal state of every server that needs approval after a daemon restart; its message names the cause of the last unanswered attempt (no GUI, timeout, another error) instead of promising a dialog.
- The daemon gains two read accessors. `approval.Gate.State` returns approval, in-flight, denial counts and the last attempt that ended without an answer. `backend.Manager.State` returns running, last use, remaining backoff and a per-server failure record: failed starts other than gate errors, unless a stop came while the start ran, and crashes, kept in memory until the next successful start or a stop. `status` builds the approval request as `Acquire` does, so it hashes the executable through the existing cache, but it never asks the gate, starts a backend or resolves a secret.
- Gate errors stay out of the failure record: a denial, a missing GUI or an unanswered dialog is an approval state, not a backend failure.
- Rejected: a `keyhole status --json` for agents, which needs the control socket and shows every profile; and a tool that retries or re-asks, which would let an agent trigger dialogs or undo a user's deny.

## Consequences

The endpoint token now also reveals this profile's approval states (denial counts, a pending CLI request id) and sanitized failure messages, which name references and variables but never values. The failure record is memory-only and lost on restart, where every server that needs approval shows `needs approval` again. A crash at the same moment as a stop, or as a successful start that joins the still-running backend, can leave a stale failure or drop a fresh one; the next start or stop corrects it. Later states, such as OAuth sign-in, extend `status` as part of their own work.
