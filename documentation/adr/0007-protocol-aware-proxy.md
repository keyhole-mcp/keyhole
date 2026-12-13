# 0007. Protocol-aware proxy with elicitation translation

Status: Accepted

## Context

Agent harnesses speak MCP to keyhole; backends speak MCP to keyhole. A byte-level relay could not inject secrets per request, isolate profiles, or bridge protocol generations: a backend may elicit by pushing a request (≤ 2025-11-25) or by returning input requests (2026-07-28), and a harness may support either. Backends are long-lived processes shared by many downstream requests, so a server-initiated elicitation has no inherent owner.

## Decision

- keyhole terminates MCP on both sides. Each (profile, server) gets its own endpoint: an MCP server that mirrors the backend's tools, prompts, resources and templates verbatim (refreshed on list requests and on upstream list-changed) and forwards calls through a backend acquired per request.
- Backends are isolated per (profile, server). Sharing across profiles happens only when the spec opts in with `shared`, keyed by the resolved content.
- Upstream elicitation is always surfaced downstream as an input request: the endpoint parks the upstream call under a random 128-bit request state and returns the elicitation; the retry carrying that state (same method and name, within the elicitation TTL, single use per round) resumes it. Pre-2026 clients get the same flow through the SDK's server-side fulfilment. Clients that do not advertise elicitation get a decline.
- Attribution: an elicitation is routed only when exactly one call is in flight on the backend; otherwise it is declined and a warning logged. A wrong guess could show one project's prompt to another caller.
- keyhole advertises neither roots nor sampling to backends.

## Consequences

keyhole must track MCP protocol changes. Concurrent calls to one backend lose elicitation (declined) rather than risk misrouting. Parked calls hold their backend until answered, expired or the endpoint closes. Roots- or sampling-dependent backends do not work through keyhole.
