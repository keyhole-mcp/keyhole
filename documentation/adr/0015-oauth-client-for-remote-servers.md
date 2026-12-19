# 0015. OAuth client for remote servers

Status: Accepted

## Context

Many remote MCP servers accept only OAuth: a request without a token gets `401` with `WWW-Authenticate`, and the client must discover the authorization server, sign the user in and refresh tokens. keyhole supports only static `headers`, so these servers fail to start. Harness-side OAuth cannot help: the harness sees only keyhole's local endpoint and its own bearer token (0008), and keyhole does not pass the upstream's challenge through.

## Decision

- The daemon is the OAuth client. A remote server may set `auth: {"type": "oauth"}` with optional `client_id`, `client_secret`, `scopes`, `issuer` and `redirect_uri`. The daemon uses the go-sdk `auth.AuthorizationCodeHandler` (authorization code with PKCE) as the transport's `OAuthHandler`. keyhole asks for a refresh token (`offline_access` where the authorization server advertises it), which 0017 depends on.
- Client registration: a configured `client_id` means a pre-registered client and disables dynamic registration, so keyhole never registers itself where the user did not intend. Without `client_secret` it is a public client that relies on PKCE alone. Without `client_id`, keyhole uses dynamic registration (RFC 7591), sending `application_type` `native` (required since MCP protocol 2026-07-28, which also deprecates dynamic registration but keeps it for authorization servers without client ID metadata document support), `grant_types` `authorization_code` and `refresh_token` (RFC 7591's default leaves out `refresh_token`) and `token_endpoint_auth_method` `none`; a server that offers none needs a pre-registered `client_id`. keyhole registers by itself, at the pinned authorization server (0016), and hands every client to go-sdk as a pre-registered client with `Issuer` set to the pinned issuer, so go-sdk checks the issuer on every sign-in whatever the registration type, including a stored registration (0017). Client ID metadata documents are not used: they need an HTTPS URL that the project hosts permanently, which is a later decision.
- `client_secret` must be a reference; `client_id` may be a literal, since it is not secret.
- `issuer` pins the authorization server: sign-in fails if the discovered one differs, so a changed MCP server cannot send the client ID and sign-in elsewhere. `issuer` is required when `client_secret` is set, because otherwise the MCP server's metadata decides which token endpoint receives the secret, and when the server URL holds references, because discovery cannot run before approval (0016).
- `redirect_uri` fixes the loopback redirect for providers that compare it exactly; without it keyhole uses `http://127.0.0.1:<port>/callback` (RFC 8252) with a random port, except that a dynamically registered client reuses the port it was registered with. If that port is taken, keyhole registers again on a new random port and replaces the stored registration.
- Validation errors: an `auth` block together with an `Authorization` header in any letter case, because injected headers replace the OAuth token; and an `auth` block together with `shared: true`, because a shared backend would let one profile act as another profile's signed-in account.

When and how the user signs in is 0016; where tokens are kept is 0017.

## Consequences

OAuth-only servers become usable without a bridge process. keyhole depends on the go-sdk's OAuth handler. Servers that offer only client ID metadata documents need a pre-registered `client_id` until a later ADR decides on hosting one. OAuth servers never share a backend across profiles. Access tokens, refresh tokens and client secrets are new plaintext places: the OAuth handler and the transport join the allowed list in AGENTS.md and `architecture.md`. Token endpoint error bodies, authorization codes and redirect URLs are never logged or put in MCP errors. Providers that require an exact redirect URI need `redirect_uri`, and its port must be free during sign-in.
