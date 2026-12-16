# 0016. OAuth sign-in through the approval gate

Status: Proposed

## Context

OAuth sign-in (0015) opens a browser and connects one of the user's accounts to an MCP server. Under 0005 and 0010, remote servers without references skip the approval gate, so a changed `keyhole.json` could add an OAuth server without the user noticing. Backends start lazily on the first request (0010): a sign-in started there would block the harness's request while the user finishes in the browser, and would run into the harness's startup timeout.

## Decision

- Every OAuth server passes the approval gate, even without references. This amends 0005's rule that remote servers without references skip the gate, and 0010's rule that `apply` gates servers with references.
- The dialog shows the MCP server origin, the authorization server, `client_id`, scopes and whether a stored sign-in exists. The authorization server is `issuer`, or else the one found by discovery before the dialog; that discovered issuer is then pinned for this approval. Discovery before approval sends no configured headers and no secrets, uses the OAuth HTTP client with a timeout and a response size limit, and fails the server with status `error` and no dialog when it cannot determine an authorization server.
- After approval, `apply` runs the sign-in synchronously. The daemon runs the loopback listener and holds the PKCE verifier; the `keyhole apply` CLI, running as the user in their terminal, opens the browser. The listener ignores requests with a wrong path or `state` and keeps waiting, checks `iss`, and exchanges the code. The pin is enforced in go-sdk through the pre-registered client's `Issuer` (0015); in addition, the daemon refuses to hand the CLI an authorization URL that does not start with the pinned server's `authorization_endpoint`. Several OAuth servers sign in one after another.
- With `approval.headless = "cli"`, the CLI prints the authorization URL and accepts the URL the browser was redirected to.
- Sign-in times out after 5 minutes and gives the server status `error`; other servers are unaffected.
- A request with no usable token fails fast: the harness gets an MCP error "sign-in required for <server>; run `keyhole apply`", the daemon logs a warning, and `keyhole status` and `keyhole apply` show the server as `sign-in required`. The daemon never opens a browser for a harness request.
- When the token endpoint rejects a refresh token (`invalid_grant`), keyhole drops the server's tokens and records the state `refresh token rejected (expired, revoked or reused); signed out`. OAuth gives no way to tell these causes apart; reuse after rotation can mean the token was stolen. The state persists in daemon memory until the next successful sign-in: requests fail with it as their MCP error, the daemon logs it as a warning, and `keyhole status` and `keyhole apply` show it.
- `keyhole auth logout <server>` deletes the server's tokens from memory and from the store (0017) and revokes them where the provider supports revocation. `keyhole status --flush-secrets` and the control API's approval revoke drop access tokens only: flush resets the token source of running OAuth connections so the next request refreshes, and revoke stops the backend as it does today. In both token store modes (0017) the refresh token survives them; only logout removes it.

## Consequences

No account is connected without an approved dialog, and a spec change that touches an OAuth server is approved again. The index README defines only `Superseded by`; accepting 0016 also adds the status `Accepted, amended by NNNN` to that convention and sets it on 0005 and 0010. Sign-in happens at a predictable moment, in the user's terminal. Whether the harness shows an MCP error to the user or only to the model depends on the harness; `apply` and `status` are the channels keyhole controls. Desktop notifications for security events are a separate decision (issue #7). Running `apply` again is the fix for expired or revoked tokens.

PKCE, not the port, protects a fixed `redirect_uri` against a local process that binds the port first: a stolen code is useless without the verifier. A same-UID process can still substitute its own account: it can replace the browser opener on the CLI's `PATH`, or, in `cli` mode, run the sign-in itself and paste back its own redirect (0005 Limits already says `cli` mode gives no protection against an unsandboxed agent). The account display in 0017 is the only sign of that.
