# 0008. Per-profile endpoints, bearer token, Host/Origin checks, dual handler routing

Status: Accepted

## Context

Agent harnesses reach keyhole over HTTP on the loopback interface. Any local process, and any web page in a local browser (via DNS rebinding or a cross-origin request), can reach a loopback port. A harness may speak a pre-2026 session protocol or the 2026-07-28 stateless protocol, and the SDK serves each from a differently configured handler.

## Decision

- Each (profile, server) endpoint lives at `127.0.0.1:<port>/p/{profile}/{server}/mcp`. Each profile has its own random bearer token; a request needs `Authorization: Bearer <token>`, compared in constant time. An empty registered token never matches.
- Host must be the listen address, `localhost:<port>` or `127.0.0.1:<port>`; Origin, when present, must be `http://localhost:<port>` or `http://127.0.0.1:<port>`; `null` and any other value are rejected. These checks run first and answer 403, before routing or auth, so a rebinding page learns nothing about which profiles exist.
- Routing: a valid `MCP-Protocol-Version` date of 2026-07-28 or later goes to a stateless Streamable HTTP handler; a missing, older or malformed value goes to a stateful one. Handlers are cached per endpoint and dropped when the registry returns a different endpoint for the same profile and server.

## Consequences

Tokens never appear in logs. A harness config holds the endpoint URL and token, never a backend secret. Both handlers per endpoint cost little but must be kept in step with the registry. A port conflict is reported at startup instead of silently serving a foreign process.
