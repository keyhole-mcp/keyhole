# 0009. Single-binary client and daemon over a peer-checked Unix socket

Status: Accepted

## Context

The daemon holds approvals and resolved secrets in memory and must outlive any one agent session. The CLI has to create profiles, list state, revoke approvals and, in headless mode, answer pending approvals. Any local process can reach a TCP port, and a browser page can reach loopback HTTP, so a TCP control API would need its own credential stored somewhere.

## Decision

- One `keyhole` binary contains both the daemon and the client CLI; client and daemon always speak the same API version when upgraded together.
- The control API is HTTP/JSON (`/v1/...`) over a Unix domain socket in the runtime directory (dir 0700, socket 0600). On every accepted connection the daemon reads the peer credentials (`SO_PEERCRED` on Linux, `LOCAL_PEERCRED` on macOS) and closes the connection unless the peer uid equals the daemon's uid.
- The data plane (MCP endpoints for harnesses) stays a separate loopback TCP listener with per-profile bearer tokens (ADR 0008); the control socket has no token.
- A stale socket file is removed at start only if it is a socket that refuses connections; a regular file or a live daemon is an error.

## Consequences

No control credential exists on disk, and browsers cannot reach the control API at all. Any process of the same user can call it, which matches the threat model: a same-uid unsandboxed attacker is out of scope, and `approval.headless = "cli"` is documented as offering no protection against such a process. Windows named pipes are not supported. HTTP over the socket keeps the client simple (`net/http`) and the API debuggable with `curl --unix-socket`.
