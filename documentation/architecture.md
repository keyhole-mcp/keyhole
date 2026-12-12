# Architecture

Current state of keyhole. Decisions and their rationale are recorded in [adr/](adr/README.md).

## Components

- `cmd/keyhole`: single binary with a cobra root command (`--version`); subcommands are added as one file each.
- `internal/version`: build version injected with ldflags.
- `internal/paths`: platform config, state and runtime directories.
- `internal/config`: daemon TOML config with defaults and validation.
- `internal/subst`: parses and expands `${scheme:ref}` secret references (single pass, `$${` escape).
- `internal/secrets`: redacted `Value`, provider registry (`Register`/`Build`), concurrency-safe TTL-cached `Resolver`, and an in-memory `Fake` for tests.
- `internal/secrets/onepassword`: registers the `op` (vault items) and `op-env` (Environment variables, whole Environments) schemes over the 1Password SDK; client is created lazily; desktop-app auth needs a CGO build.
- `internal/secrets/keyring`: registers the `keyring` scheme over the OS keyring (service `keyhole`); exports `Set` and `Lookup`.
- `internal/spec`: `keyhole.json` model (parse, validate, canonical hash of the unresolved spec) and `Resolve`, which expands references and builds the child environment (allowlisted daemon env, then `envFrom`, then `env`). `Resolved` prints only a secret-free summary.
- `internal/approval`: approval gate keyed by profile, server, spec hash and executable sha256, kept in memory; native GUI dialogs (osascript, zenity, kdialog), headless CLI queue, rate limit after repeated denials.
- `internal/upstream`: `Connect` starts a stdio backend (approved executable, resolved env, stderr to debug log) or dials a Streamable HTTP backend with injected secret headers, as an MCP client; relays elicitation, progress and list-changed callbacks to `Handlers`. Advertises no roots or sampling capability. Protocol version is negotiated; elicitation works on both pushed and multi-round-trip generations.
- `internal/backend`: `Manager` owns upstream backends. `Acquire` checks the approval gate (every call, per profile), resolves secrets and connects lazily, one connect for concurrent callers. Backends are private per (profile, server); specs with `shared` are keyed by their resolved content and shared across profiles. `InFlight` attributes elicitation (only when exactly one call runs) and progress (by token) to callers; list-changed fans out to listeners. Idle backends (no calls for the idle timeout) are stopped by a 30 s sweep; a crashed or failed backend reconnects on the next `Acquire` after a backoff of 1 s, 2 s, 4 s ... 30 s, the backoff restarts from 1 s after a connection that stayed up 30 s. `Backend.Err` wraps upstream errors as `server <name>: ...` without the backend URL.
- `internal/proxy`: `Endpoint`, the MCP server for one (profile, server). It mirrors the backend's tools, prompts, resources and templates (synced on list requests without a cursor, before the first call, and in the background on upstream list-changed) and forwards `tools/call`, `prompts/get` and `resources/read`, acquiring the backend per request. Upstream elicitation is returned downstream as an input request (`e1`) with a random 128-bit request state; the parked upstream call resumes on the matching retry (same method and name, single use) and is cancelled after the elicitation TTL, when its request fails, or on `Close`. Clients without the elicitation capability get a decline. Progress is relayed under a fresh upstream token. Downstream cancellation cancels the upstream call. Upstream errors pass through `Backend.Err`.
- `internal/dataplane`: `NewHandler` serves `/p/{profile}/{server}/mcp` for each proxy `Endpoint` found through a `Registry` (`Lookup`, `Touch`); `Serve` binds the listen address (config validation and `Serve` reject anything but `localhost` or a loopback IP) and shuts down on context cancel. Stateful sessions close after 10 minutes idle; cancelling a stateless request cancels the upstream call. Checks run in order: Host (listen address, `localhost:<port>` or `127.0.0.1:<port>`) and Origin (absent, or `http://localhost:<port>` / `http://127.0.0.1:<port>`) else 403; unknown path, profile or server 404; `Authorization: Bearer <token>` (constant-time compare, per-profile token) else 401. Requests with `MCP-Protocol-Version` >= `2026-07-28` go to a stateless Streamable HTTP handler, all others to a stateful one; handlers are cached per endpoint and replaced when the registry returns a new endpoint and evicted when the endpoint is gone. Every authenticated request touches the profile.
- `internal/testserver`, `internal/testutil`: MCP test backend (tools echo_env, argv0, cwd, ask_user, ask_twice, ask_user_push, slow, cancelled, client_caps, crash, add_tool; prompts greet, confirm; resource test://hello) and a helper that builds it for tests.

## Threat model

keyhole defends against secrets landing in files, git or backups, and against an agent (an LLM with shell access, possibly prompt-injected) reading or exfiltrating them.

Without a sandbox: no secrets in any file; secrets are resolved only for user-approved specs via the GUI gate; the harness file holds no secrets; with 1Password, other processes cannot read the vault without 1Password's per-app authorization.

Only with a sandbox: backend env hidden from `/proc/<pid>/environ`; keyring items unreadable via `secret-tool`/`security`; daemon binary, unit and state files protected from tampering. A determined same-UID, unsandboxed attacker can defeat any user-space daemon.
