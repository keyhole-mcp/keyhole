# 0015. OAuth client for remote servers

Status: Proposed

## Context

Many remote MCP servers accept only OAuth: a request without a token gets `401` with `WWW-Authenticate`, and the client must discover the authorization server, sign the user in and refresh tokens. keyhole supports only static `headers`, so these servers fail to start. Harness-side OAuth cannot help: the harness sees only keyhole's local endpoint and its own bearer token (0008), and keyhole does not pass the upstream's challenge through.

## Decision

- The daemon is the OAuth client. A remote server may set `auth: {"type": "oauth"}` with optional `client_id`, `client_secret`, `scopes`, `issuer` and `redirect_uri`. The daemon uses the go-sdk `auth.AuthorizationCodeHandler` (authorization code with PKCE) as the transport's `OAuthHandler`.
- Client registration: a configured `client_id` means a pre-registered client and disables client ID metadata documents and dynamic registration, so keyhole never registers itself where the user did not intend. Without `client_secret` it is a public client that relies on PKCE alone. Without `client_id`, keyhole uses a client ID metadata document or dynamic registration, whichever the authorization server supports.
- `client_secret` must be a reference; `client_id` may be a literal, since it is not secret.
- With `issuer` set, sign-in fails if the discovered authorization server differs, so a changed MCP server cannot redirect the client ID and sign-in elsewhere.
- `redirect_uri` fixes the loopback redirect for providers that compare it exactly; without it keyhole uses `http://127.0.0.1:<random port>/callback` (RFC 8252).
- An `auth` block together with an `Authorization` header is a validation error, because injected headers replace the OAuth token.
- Tokens are per profile. An OAuth server's identity is part of `Resolved.SharedKey`, so profiles never share a backend that is signed in as different users.

When and how the user signs in is 0016; where tokens are kept is 0017.

## Consequences

OAuth-only servers become usable without a bridge process. keyhole depends on the go-sdk's OAuth handler and follows its support for registration methods. Access tokens, refresh tokens and client secrets are new plaintext places: the OAuth handler and the transport join the allowed list in AGENTS.md and `architecture.md`. Providers that require an exact redirect URI need `redirect_uri`, and its port must be free during sign-in.
