# 0021. Built-in keyhole MCP server

Status: Accepted

## Context

An agent in a fresh project has nothing that explains keyhole, and it cannot check a `keyhole.json` it drafts without the user running `keyhole apply`. The CLI needs the control socket, which a sandbox may block, and it covers every project. An agent can help write `keyhole.json` without ever seeing a secret: it writes only references, and the user approves the servers in the usual dialog.

## Decision

- Every applied profile gets one extra MCP server named `keyhole`, served by the daemon itself (`internal/builtin`, a go-sdk server per profile) behind the same data plane as the proxy endpoints: the same URL pattern, profile bearer token, Host/Origin checks and touch-for-prune. `keyhole apply` emits it like any server, and works without a `keyhole.json`, so a new project starts with `apply`.
- It starts no process and resolves no secret, so the approval gate is not involved. It holds the profile id and a narrow read-only view of daemon state, never the token.
- Its tools are read-only and scoped to the calling profile: `bootstrap` (how to write `keyhole.json`, with the enabled schemes and the servers already applied) and `validate` (a `keyhole.json` text checked as `apply` would, plus schemes, commands on the daemon's PATH, and the diff against the stored spec). No tool changes daemon state: an agent must not undo a user's deny or trigger dialogs by itself. No tool checks whether a reference exists in a vault, which would let an agent probe vault contents.
- `keyhole` is a reserved server name. A profile stored before the reservation with a user server of that name keeps working for its other servers; the built-in server takes the name, and the next `apply` fails until the user renames it.
- Rejected: a pseudo-backend through the backend manager, which drags the gate, backoff and idle stop into something with no backend; and a `keyhole mcp-builtin` subprocess, which would have to pass or be exempted from the gate and would need the control socket to read the stored spec.

## Consequences

A sandboxed agent holding only the endpoint token now sees this profile's server names and reference strings, and whether a command exists on the daemon's PATH or at an absolute path. None of it is secret, and other profiles stay unreachable. Every harness file gains one entry, also in projects that never use it; there is no opt-out at first. Later tools on this server, and later changes to the spec format, update `bootstrap` and `validate` as part of their own work.
