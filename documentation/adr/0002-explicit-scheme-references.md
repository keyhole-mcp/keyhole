# 0002. Explicit scheme references, no bare variables

Status: Accepted

## Context

MCP server configs need secrets in `env`, `args`, `url` and `headers`. A bare `${VAR}` would hide which secret manager supplies the value, which matters when the user approves a spec, and would invite accidental reads of the daemon's own environment.

## Decision

- References are `${scheme:ref}` with an explicit scheme: `${op://Vault/Item/field}` (1Password item), `${op-env:<environment>/VAR}` (1Password Environment variable) and `${keyring:<account>}` (OS keyring).
- A bare `${NAME}`, an unknown scheme, an empty path or an unterminated `${` is a validation error.
- `$${` escapes a literal `${`; its content is not parsed.
- Expansion is single pass: resolved values are never re-scanned. Error messages name the reference, never its value.
- To import a whole 1Password Environment, a server uses `envFrom: ["op-env:<environment>"]` instead of one reference per variable.
- Parsing lives in `internal/subst` as a hand-written scanner with no regexp.

## Consequences

The approval prompt can show exactly which manager each secret comes from. Environment-variable passthrough needs an explicit scheme or `env` entry. New managers add a scheme to `subst.KnownSchemes` and a provider.
