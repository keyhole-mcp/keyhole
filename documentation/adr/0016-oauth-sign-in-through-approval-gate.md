# 0016. OAuth sign-in through the approval gate

Status: Proposed

## Context

OAuth sign-in (0015) opens a browser and connects one of the user's accounts to an MCP server. Today, remote servers without references skip the approval gate (0005), so a changed `keyhole.json` could add an OAuth server without the user noticing. Backends start lazily on the first request (0010): a sign-in started there would block the harness's request while the user finishes in the browser, and would run into the harness's startup timeout.

## Decision

- Every OAuth server passes the approval gate, even without references. The dialog shows the MCP server origin, `issuer` (when set), `client_id`, scopes and whether a stored sign-in exists.
- After approval, `apply` runs the sign-in synchronously: the browser opens, and a one-shot loopback listener checks `state` and `iss` and exchanges the code. Several OAuth servers sign in one after another.
- With `approval.headless = "cli"`, the CLI prints the authorization URL and accepts the URL the browser was redirected to.
- Sign-in times out after 5 minutes and gives the server status `error`; other servers are unaffected.
- A request with no usable token fails fast: the harness gets an MCP error "sign-in required for <server>; run `keyhole apply`", the daemon logs a warning, and `keyhole status` and `keyhole apply` show the server as `sign-in required`. The daemon never opens a browser for a harness request.
- If the provider rejects a refresh token as reused, which can mean the token was stolen, keyhole drops the server's tokens and records the state `refresh token rejected as reused, possibly stolen; signed out`. The state persists in daemon memory until the next successful sign-in: requests fail with it as their MCP error, the daemon logs it as a warning, and `keyhole status` and `keyhole apply` show it.
- `keyhole auth logout <server>` forgets the server's tokens and revokes them where the provider supports revocation; `keyhole status --flush-secrets` also drops them.

## Consequences

No account is connected without an approved dialog, and a spec change that touches an OAuth server is approved again. Sign-in happens at a predictable moment, in the user's terminal. Whether the harness shows an MCP error to the user or only to the model depends on the harness; `apply` and `status` are the channels keyhole controls. Desktop notifications for security events such as token reuse are a separate decision (issue #7). Running `apply` again is the fix for expired or revoked tokens, which is one more step than a sign-in started by the request. Without stored tokens (0017), every daemon restart means a browser sign-in at the next `apply`.
