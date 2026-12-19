# Architecture

Current state of keyhole. Decisions and their rationale are recorded in [adr/](adr/README.md).

## Overview

```mermaid
flowchart LR
  subgraph project[Project]
    KJ[keyhole.json<br/>references only]
    HF[.mcp.json / .codex/config.toml<br/>localhost URL + token]
  end
  CLI[keyhole CLI]
  subgraph daemon[keyhole daemon]
    CTL[control API<br/>Unix socket]
    GATE[approval gate]
    RES[secret resolver<br/>TTL cache]
    DP[data plane<br/>127.0.0.1:7317]
    EP[proxy endpoints<br/>one per profile+server]
    MGR[backend manager]
    ST[(profiles.json)]
  end
  PM[(1Password / OS keyring)]
  H[Harness<br/>Claude Code, Codex]
  B[MCP backends<br/>stdio process / HTTP]
  GUI[native dialog]
  KJ --> CLI
  CLI -->|apply, remove, status| CTL
  CLI -->|writes| HF
  CTL --> ST
  CTL --> GATE
  GATE --> GUI
  H -->|reads| HF
  H -->|Streamable HTTP + bearer token| DP
  DP --> EP --> MGR
  MGR --> GATE
  MGR --> RES --> PM
  MGR --> B
```

## Apply flow

```mermaid
sequenceDiagram
  participant C as keyhole apply
  participant D as daemon (control API)
  participant G as approval gate
  participant U as user (dialog)
  participant S as profile store
  C->>C: read keyhole.json, validate
  C->>D: PUT /v1/profiles/{id} (project dir, spec)
  D->>D: validate, canonicalize project dir, diff against stored spec
  loop each local server and each server with references
    D->>G: Check(profile, server, spec hash, executable sha256)
    alt remembered
      G-->>D: approved
    else new or changed
      G->>U: show command, executable, references (no values)
      U-->>G: allow or deny
      G-->>D: approved, denied or auto-denied
    end
  end
  D->>S: store unresolved spec and token (token kept on re-apply)
  D->>D: swap endpoints of added and changed servers, stop backends of removed and changed ones
  D-->>C: per server status, URL, Authorization header, previously managed names
  C->>C: make git ignore the harness file, then merge entries into it
  C->>D: PUT /v1/profiles/{id}/managed (emitted names)
```

No secret is resolved during apply; the dialog is the only point where a spec needs a human. Backends start on the first request.

## Request flow

```mermaid
flowchart TD
  R[HTTP request] --> HO{Host and Origin<br/>loopback, listen port?}
  HO -- no --> F403[403]
  HO -- yes --> PA{path /p/profile/server/mcp<br/>known?}
  PA -- no --> F404[404]
  PA -- yes --> TK{Bearer token of the<br/>profile matches?}
  TK -- no --> F401[401]
  TK -- yes --> PV{MCP-Protocol-Version<br/>at least 2026-07-28?}
  PV -- yes --> SL[stateless Streamable HTTP handler]
  PV -- no --> SF[stateful handler<br/>sessions idle out after 10 min]
  SL --> EP[proxy Endpoint]
  SF --> EP
  EP --> ACQ[Manager.Acquire per request]
  ACQ --> GT[approval gate check]
  GT --> CON[resolve secrets, connect lazily]
  CON --> UP[forward to upstream session]
```

Both handler kinds serve the same per-endpoint MCP server. `Acquire` runs for every forwarded request; sessions are never cached across requests, so a crashed or idle-stopped backend reconnects transparently. Tools, prompts, resources and templates are mirrored from the backend and re-synced when it reports a list change.

## Elicitation flow

```mermaid
sequenceDiagram
  participant H as Harness
  participant E as proxy Endpoint
  participant B as backend
  H->>E: tools/call
  E->>B: tools/call (upstream session)
  B-->>E: elicitation request
  E->>E: park the upstream call under a random RequestState
  E-->>H: result with InputRequests + RequestState
  H->>H: ask the user
  H->>E: tools/call retry with InputResponses + RequestState
  E->>B: elicitation response (resumes the parked call)
  B-->>E: tool result
  E-->>H: tool result
```

The SDK server fulfils the same flow for clients of the older protocol generation. A client without the elicitation capability gets a decline. When several calls are in flight on one backend the elicitation is declined and a warning is logged, because it cannot be attributed. Parked calls expire after the elicitation timeout. Roots and sampling are not advertised to backends.

## Secret flow

```mermaid
flowchart LR
  P[(1Password / keyring)] -->|secrets.Value, redacted| R[Resolver<br/>in-memory cache, 5 min]
  R --> E[child env assembly<br/>spec.Resolve]
  R --> H[header injection<br/>RoundTripper]
  E --> B[stdio backend process]
  H --> U[HTTP backend request]
```

Plaintext exists only in the provider's own code, the in-memory resolver cache, child environment assembly (`spec.Resolve`, and thus the backend process), the HTTP header injection transport, `upstream.Connect` revealing the backend URL for the transport and `sanitize`/`urlSecretForms` revealing it to redact it from errors, `Resolved.SharedKey` hashing revealed values, the 1Password service-account token, which `keyring.Lookup` hands to `onepassword.TokenLookup` as a string, and `keyhole secret test`, which reveals a value only to print its length. Resolved `args` are part of the backend's command line, which every local user can read through `/proc/<pid>/cmdline` and `ps` (Linux without `hidepid`), so secrets belong in `env`, never in `args`. Every value is a `secrets.Value` that prints as `[REDACTED]`; errors and logs never contain values, and upstream errors that could embed a secret-bearing URL are sanitized. Secrets are resolved at backend spawn; a rotated secret takes effect on the next spawn. Approvals live in memory only. Backend stderr is the exception to "never logged" for secrets a backend prints itself: each stderr line is logged at info with the server name, so a secret a backend writes to stderr reaches the daemon log (journald on Linux, `~/Library/Logs/keyhole.log` on macOS) and thus the disk. `log_level = "warn"` drops those lines.

## State on disk

| Location | Content |
| --- | --- |
| Config (`$XDG_CONFIG_HOME/keyhole/config.toml`; macOS `~/Library/Application Support/keyhole/`) | Daemon configuration, no secrets. |
| State (`$XDG_STATE_HOME/keyhole/profiles.json`; macOS same support directory) | Per profile: project directory, harness, unresolved spec with references only, endpoint token, managed server names, last used. Directory 0700, file 0600, atomic writes. |
| Runtime (`$XDG_RUNTIME_DIR/keyhole/control.sock`; macOS same support directory) | Control socket, directory 0700, socket 0600, peer uid checked. |
| Project | `keyhole.json` (committed) and the generated harness file (ignored by git; localhost URLs and the endpoint token only). A harness file written with `--out` outside the project is ignored through the `info/exclude` of the git repository it is in, if any. |
| Service files | systemd user unit or launchd plist holding the executable path and `PATH`. |

keyhole never writes approvals, resolved secrets or backend state to disk. The one leak path is backend stderr: keyhole logs each line a backend writes to stderr at info level to the daemon log (journald on Linux, `~/Library/Logs/keyhole.log` on macOS), so a secret a backend prints to stderr ends up in that log on disk. Set `log_level = "warn"` to drop backend stderr. The daemon hardens itself at startup (`internal/harden`, before any secret is resolved): `RLIMIT_CORE=0` on both platforms; on Linux non-dumpable, so same-user processes cannot read its memory or cached secrets through ptrace, `/proc/<pid>/mem` or a core file; on macOS `PT_DENY_ATTACH`, which blocks ptrace attach only, not `task_for_pid`-based readers (a debugger with Developer Tools access, or root). Root, backend environments (sandbox tier), swap (use encrypted swap or zram) and unzeroed expired values in Go memory remain exposed; `kernel.yama.ptrace_scope=1` is optional extra hardening.

## Components
- `cmd/keyhole`: single binary with a cobra root command (`--version`); subcommands are added as one file each. `keyhole daemon` installs a JSON `slog` handler on stderr at `log_level` as the process default logger, so every package logs JSON.
- `internal/version`: build version injected with ldflags.
- `internal/paths`: platform config, state and runtime directories.
- `internal/config`: daemon TOML config with defaults and validation.
- `internal/subst`: parses and expands `${scheme:ref}` secret references (single pass, `$${` escape).
- `internal/secrets`: redacted `Value`, provider registry (`Register`/`Build`), concurrency-safe TTL-cached `Resolver` (`Flush` clears the cache and calls `Flush` on every provider implementing `Flusher`), and an in-memory `Fake` for tests.
- `internal/secrets/onepassword`: registers the `op` (vault items) and `op-env` (Environment variables, whole Environments) schemes over the 1Password SDK; the client is created lazily and shared by both schemes; desktop-app auth needs a CGO build. A failed creation is not cached, except a creation the user denied at the desktop app's authorization prompt (same recognition as below; only with `auth = "desktop"`, only while the caller's context is live, and never for an error wrapping `context.Canceled` or `context.DeadlineExceeded`): that denial is remembered for 60 s on the one shared client, during which every 1Password lookup (`op` and `op-env`, every profile) that the resolver cache does not answer returns it at once ("1Password authorization was denied; keyhole asks again after <time>") without creating a client, so each request does not prompt again; a caller whose context ended while it waited (for example behind an open prompt) returns its context error without creating a client; `Resolver.Flush` (`keyhole status --flush-secrets`) forgets it through the `secrets.Flusher` interface. Each desktop-auth client creation logs one info line, `asking 1Password to authorize keyhole`, with the reference scheme (`op` or `op-env`) and no reference or value; a creation normally makes 1Password prompt, but one within 1Password's authorization window (for example the retry after a transient error) may not. A cached client, the denial cooldown and service-account auth log nothing. On Linux 1Password cannot read the non-dumpable daemon's `/proc/<pid>/exe`, so its prompt shows "Unknown Application" for the service and the terminal app when the daemon runs from a terminal (ADR 0012); the log line lets the user match the prompt to keyhole. The daemon sets `onepassword.PromptHint` to `HardenedPromptHint(runtime.GOOS)`, so on Linux the line also carries a `hint` attribute saying so; the unhardened CLI (`keyhole secret test`) sets no hint. When a call fails with anything other than a permanent error (reference, item, field or Environment missing, ambiguous or invalid; rate limit; caller cancelled; the user denying 1Password's authorization prompt, where a socket or file "permission denied" does not count as a denial; recognised from the SDK's typed errors and the core's message text, unrecognised errors count as connection errors), the client is dropped if it is still the cached one (generation compare, so concurrent failures recreate it once) and the call is retried once with a new client; the retry's error is returned; the Resolver's wrapper names the reference, so the provider's own errors (both schemes) do not repeat it. A stopped, locked or restarted 1Password app therefore fails only the servers resolving 1Password references, and a later connection recovers without a daemon restart. 1Password authorizes the daemon process per account; that authorization lapses after 10 minutes of inactivity or when 1Password locks, and a restarted daemon is a new process. The resolver cache (`timeouts.secret_cache`) answers repeat lookups without contacting 1Password.
- `internal/secrets/keyring`: registers the `keyring` scheme over the OS keyring (service `keyhole`); exports `Set` and `Lookup`.
- `internal/spec`: `keyhole.json` model (parse, validate, canonical hash of the unresolved spec) and `Resolve`, which expands references and builds the child environment (allowlisted daemon env, then `envFrom`, then `env`). `Resolved` prints only a secret-free summary.
- `internal/approval`: approval gate keyed by profile, server, spec hash and executable sha256, required for every stdio server and for any server with references (the hash is cached per path and recomputed whenever the file's device, inode, size, mtime or ctime changes), kept in memory; native GUI dialogs (`/usr/bin/osascript`; on Linux `zenity` or `kdialog`), headless CLI queue, rate limit after repeated denials. On Linux `zenity`, `kdialog` and `systemctl` are looked up only in `/usr/bin`, `/bin`, `/usr/local/bin` and `/run/current-system/sw/bin`, never on `PATH`; a candidate is used only if, after resolving symlinks, the file and its directory are owned by root and not group or world writable (none found: `ErrNoGUI`, naming the directories searched). Each dialog reads `DISPLAY`, `WAYLAND_DISPLAY` and `XAUTHORITY` from `systemctl --user show-environment` (2 s timeout; shell-quoted values skipped); non-empty values override the daemon's own environment, which is the fallback when systemctl fails. `XDG_RUNTIME_DIR` and `DBUS_SESSION_BUS_ADDRESS` always come from the daemon's own environment. The merged values decide whether a display exists (else `ErrNoGUI`) and form the dialog process environment.
- `internal/upstream`: `Connect` starts a stdio backend (approved executable, resolved env, each stderr line logged at info with the server name) or dials a Streamable HTTP backend with injected secret headers, as an MCP client; relays elicitation, progress and list-changed callbacks to `Handlers`. Advertises no roots or sampling capability. Protocol version is negotiated; elicitation works on both pushed and multi-round-trip generations.
- `internal/backend`: `Manager` owns upstream backends. `Acquire` checks the approval gate (every call, per profile), resolves secrets and connects lazily, one connect for concurrent callers. Backends are private per (profile, server); specs with `shared` are keyed by their resolved content and shared across profiles. `InFlight` attributes elicitation (only when exactly one call runs) and progress (by token) to callers; list-changed fans out to listeners. `StopServer`/`StopProfile` stop a server's or profile's backends (shared backends stop when no profile holds them). Idle backends (no calls for the idle timeout) are stopped by a 30 s sweep; a crashed or failed backend reconnects on the next `Acquire` after a backoff of 1 s, 2 s, 4 s ... 30 s, the backoff restarts from 1 s after a connection that stayed up 30 s. `Backend.Err` wraps upstream errors as `server <name>: ...` without the backend URL. A failed `Acquire` (gate denial, secret resolution, connect) is logged as a `backend start failed` warning with `server`, `profile` and the error (reference and variable names, never values; upstream errors sanitized), at most once per 30 s for the same profile, server and message; a cancelled caller or a closed manager is not logged. `Close` stops all backends in parallel and waits at most 30 s.
- `internal/proxy`: `Endpoint`, the MCP server for one (profile, server). It mirrors the backend's tools, prompts, resources and templates (synced on list requests without a cursor, before the first call, and in the background on upstream list-changed) and forwards `tools/call`, `prompts/get` and `resources/read`, acquiring the backend per request. Upstream elicitation is returned downstream as an input request (`e1`) with a random 128-bit request state; the parked upstream call resumes on the matching retry (same method and name, single use) and is cancelled after the elicitation TTL, when its request fails, or on `Close`. Clients without the elicitation capability get a decline. Progress is relayed under a fresh upstream token. Downstream cancellation cancels the upstream call. Upstream errors pass through `Backend.Err`.
- `internal/dataplane`: `NewHandler` serves `/p/{profile}/{server}/mcp` for each proxy `Endpoint` found through a `Registry` (`Lookup`, `Touch`); `Listen` binds the listen address (config validation and `Listen` reject anything but `localhost` or a loopback IP; an address in use is reported with a hint), `ServeListener`/`Serve` serve until context cancel. Stateful sessions close after 10 minutes idle; cancelling a stateless request cancels the upstream call. Checks run in order: Host (listen address, `localhost:<port>` or `127.0.0.1:<port>`) and Origin (absent, or `http://localhost:<port>` / `http://127.0.0.1:<port>`) else 403; unknown path, profile or server 404; `Authorization: Bearer <token>` (constant-time compare, per-profile token) else 401. Requests with `MCP-Protocol-Version` >= `2026-07-28` go to a stateless Streamable HTTP handler, all others to a stateful one; handlers are cached per endpoint and replaced when the registry returns a new endpoint and evicted when the endpoint is gone. Every authenticated request touches the profile.
- `internal/harden`: `Process()`, called first in `keyhole daemon`; Linux `prctl(PR_SET_DUMPABLE, 0)` and `RLIMIT_CORE=0`, macOS `PT_DENY_ATTACH` and `RLIMIT_CORE=0`, other platforms `errors.ErrUnsupported`. Failure is fatal. Dumpable resets on execve, so backends are unaffected.
- `internal/service`: `Render`, `Install`, `Uninstall`, `Status` for the daemon service. Linux writes the systemd user unit (`Type=notify`, `Restart=on-failure`, `LimitCORE=0`, `Environment=PATH=` captured at install (absolute entries only; control characters in the executable or PATH are refused), `ExecStart` quoted per systemd rules) and runs `systemctl --user daemon-reload` and `enable --now`, plus `restart` whenever the unit already existed; it prints the `import-environment` hint when `show-environment` lacks `DISPLAY` and `WAYLAND_DISPLAY`. macOS writes `~/Library/LaunchAgents/io.github.mahe-fi.keyhole.plist` (XML-escaped, PATH in `EnvironmentVariables`, core limit 0 in `SoftResourceLimits`/`HardResourceLimits`, logs to `~/Library/Logs/keyhole.log`) and uses `launchctl bootstrap`, `bootout` then `bootstrap` (when the plist changed) or `kickstart -k`; uninstall always runs `bootout` and tolerates "not loaded". Home directory lookup failures are errors. Files are 0644 and hold only the executable path and PATH. Commands run through injectable `Options`; other platforms return `errors.ErrUnsupported`. The CLI is `keyhole service install|uninstall|status`.
- `internal/testserver`, `internal/testutil`: MCP test backend (tools echo_env, argv0, cwd, ask_user, ask_twice, ask_user_push, slow, cancelled, client_caps, crash, add_tool; prompts greet, confirm; resource test://hello; `KEYHOLE_TESTSERVER_EXIT_DELAY_MS` delays its exit), a helper that builds it for tests, and `ShortTempDir` for unix socket paths that fit `sun_path` on macOS.
- `internal/profile`: `Store` keeps profiles (project dir, harness, unresolved spec with secret references only, endpoint token, managed server names, last used/updated) in one JSON file (dir 0700, file 0600, atomic tmp+fsync+rename). `Open` fails on an unparseable file; `Get`/`List` return deep copies. `Touch` updates memory and persists at most once a minute; `Flush` persists pending touches. The id is `<sanitized basename, <=32 chars>-<8 hex of sha256(realpath)>`. `Diff` compares specs by server hash; `Prunable` is true when the project dir is gone (stat reports it missing; any other stat error keeps the profile and logs a warning) or unused longer than the max age. The token is an endpoint credential and is never logged.
- `internal/control`: control API, HTTP/JSON over the Unix socket `<runtime>/control.sock` (dir 0700, socket 0600). Every accepted connection is checked with `SO_PEERCRED` (Linux) or `LOCAL_PEERCRED` (macOS) and closed unless the peer uid is the daemon's. A stale socket is replaced only if it is a socket nobody serves. Bodies are limited to 1 MiB, unknown JSON fields are rejected, errors are `{"error": "..."}`, unknown routes 404. Routes: `PUT /v1/profiles/{id}` (apply; `id` must be the profile id of `projectDir`), `PUT /v1/profiles/{id}/managed` (JSON array of names emitted into the harness file), `DELETE /v1/profiles/{id}`, `GET /v1/profiles`, `GET /v1/status` (profiles, backends, providers, pending approvals), `POST /v1/secrets/flush`, `POST /v1/prune` (returns removed ids), `GET /v1/approvals` (approved and pending), `DELETE /v1/approvals/{profile}/{server}` (revoke and stop the backend), `POST /v1/approvals/pending/{id}/approve` and `/deny` (403 unless `approval.headless = "cli"`). `Client` wraps every route; a missing or refusing socket yields `ErrDaemonDown` with start instructions; `Apply` has no timeout of its own because it waits on approval dialogs.
- `internal/daemon`: `Run` builds the resolver (configured providers; the 1Password service-account token is read from the keyring), the approval gate (native dialog; without a GUI the CLI queue when `approval.headless = "cli"`, else an error), the backend manager, the profile store (`<state>/profiles.json`) and the endpoints of every stored profile, then binds the data plane (URLs use the bound address) and the control socket, prunes, and signals `READY=1` to systemd (Linux). Apply: validate the spec (400 on error), canonicalize the project dir (symlinks resolved; stored, used for backends and shown in the dialog), refuse with 409 when the stored profile of that id belongs to another project dir, diff against the stored profile, give status `error` without asking to every server with a reference whose scheme has no enabled provider (`server <name> uses <ref> but no provider for scheme "<scheme>" is enabled; enable [providers.<table>] in the daemon config`, where `config.ProviderTable` maps `op` and `op-env` to `onepassword` and `keyring` to `keyring`), run the approval gate synchronously for every stdio server and every server with references; remote servers without references skip it (a remembered approval passes without a dialog; status `ready`, `denied` (also when auto-denied), or `error` with the message), store the profile keeping its token, swap in new endpoints for added and changed servers, close replaced endpoints and stop backends of removed and changed servers; every server gets `http://<listen>/p/<id>/<name>/mcp` and `Authorization: Bearer <token>`, a denied one too. `DELETE /v1/approvals/{profile}/{server}` answers 404 for an unknown profile or server. Once shutdown begins, mutations (apply, remove, managed, prune) answer 503 and shutdown waits for running ones. Prune (at start, hourly, on request) removes profiles whose project dir is gone or that were unused for `prune_after`: close endpoints, stop backends, delete. On context cancel it signals `STOPPING=1`, stops both servers, closes endpoints, flushes the store, closes the manager and removes the socket.
- `internal/harness`: `Emitter` interface (`Name`, `DefaultPath`, `Write`), registry (`Register`/`Get`; emitter packages register in `init`, so callers import them for side effects), optional `Warner`, and shared helpers: `Merge` (name validation, foreign-entry check, stale managed removal), `WriteFileAtomic` (temp + rename, file 0600, dir 0700, no rewrite when identical), `EnsureGitignored` (appends `/<path>` to the project's `.gitignore`; `ErrTracked` when git tracks the file) and `EnsureExcluded` (for a file outside the project: finds the work tree containing it from its nearest existing directory with symlinks resolved, and appends `/<path>`, glob characters escaped, to the file `git rev-parse --git-path info/exclude` names, which is the common one in a linked worktree; the line is added once; an error when git still does not ignore the file afterwards, which happens when a `!` rule in a `.gitignore` overrides it; no-op outside a work tree, including inside `.git`; `ErrTracked` when git tracks the file). In both, git runs with `LC_ALL=C`, treats the path literally (`./<path>` for `check-ignore`, `--literal-pathspecs` for the tracked check), and runs without any `GIT_*_PATHSPECS` variable and without the inherited variables that tie it to another repository or change repository discovery, git's `rev-parse --local-env-vars` list plus `GIT_NAMESPACE` and `GIT_CEILING_DIRECTORIES`. `internal/harness/claudecode` merges `mcpServers.<name> = {type: http, url, headers}` into `.mcp.json`; `internal/harness/codex` merges `[mcp_servers.<name>]` (`url`, `http_headers`, `startup_timeout_sec = 90`) into `.codex/config.toml` and warns that Codex only reads it in trusted projects (comments and key order of that file are not preserved). A name present in the file but not managed by keyhole yields `ErrForeignEntry` unless forced; unparseable files are left untouched. Files contain only localhost URLs and the endpoint token.
- `test/e2e`: end-to-end tests (build tag `integration`). They build `keyhole` with `-tags integration` and the test server, run the real daemon with an isolated `HOME` (plus `XDG_*` directories on Linux; on macOS the daemon's directory is under that `HOME`) below a short temp root that keeps the socket path within `sun_path`, and a free port, and drive `apply`, a go-sdk client call, `remove` and SIGTERM shutdown. The `[testing]` config table (`fake_approver`, `fake_provider`) is compiled in only with `-tags integration` (`internal/config/testing_integration.go`, wired in `cmd/keyhole/testing_integration.go`, with a startup warning); normal and release builds reject the table.

## Threat model

keyhole defends against secrets landing in files, git or backups, and against an agent (an LLM with shell access, possibly prompt-injected) reading or exfiltrating them.

```mermaid
flowchart TB
  subgraph A[Holds without a sandbox]
    A1[no secrets in any file]
    A2[secrets resolved only for specs approved in the native dialog]
    A3[harness file holds no secrets]
    A4[1Password: per-app authorization for other processes]
  end
  subgraph B[Holds only with a sandbox]
    B1[backend env hidden from /proc and ps]
    B2[keyring items unreadable via secret-tool / security]
    B3[daemon binary, unit and state protected from tampering]
  end
```

Without a sandbox: no secrets in any file; secrets are resolved only for user-approved specs via the GUI gate; the harness file holds no secrets; with 1Password, other processes cannot read the vault without 1Password's per-app authorization.

Only with a sandbox: backend env hidden from `/proc/<pid>/environ`; keyring items unreadable via `secret-tool`/`security`; daemon binary, unit and state files protected from tampering. A determined same-UID, unsandboxed attacker can defeat any user-space daemon.

The sandbox tier also requires the sandbox to deny the agent the control socket (`$XDG_RUNTIME_DIR/keyhole/control.sock` on Linux, `~/Library/Application Support/keyhole/control.sock` on macOS) and the config and state directories. On Linux it must also deny the systemd user manager (all of `$XDG_RUNTIME_DIR/systemd/`, including its `private` socket) and the session bus (`$XDG_RUNTIME_DIR/bus`): the dialog takes `DISPLAY`, `WAYLAND_DISPLAY` and `XAUTHORITY` from the user manager's environment, so a process that can run `systemctl --user set-environment` can point the dialog at a display it controls and approve it. The dialog programs come only from root-owned system directories, never from the daemon's `PATH`. Backend commands are found through that `PATH`, which usually includes user-writable directories (`~/.local/bin`, `~/go/bin`, `/opt/homebrew/bin`), so the sandbox should also deny the agent writes to them: pinning asks again when such a binary changes, but the dialog then shows the new path, or the same path with a new hash when the binary was overwritten in place, which is easy to approve by mistake. The approval gate covers every local server, with or without references, so a process that reaches the socket cannot make the daemon spawn a command without a dialog; with `approval.headless = "cli"` it can approve pending requests itself. The peer-uid check limits the socket to the daemon's user, not to a trusted process of that user. The agent itself needs none of these: the loopback data plane only needs the endpoint URL and token from the harness file. The sandbox should also deny writes to the keyhole binary and to service configuration (on Linux every writable directory that `systemd-analyze --user unit-paths` lists, including `~/.config/systemd/`, `~/.local/share/systemd/` and `$XDG_RUNTIME_DIR/systemd/`, since a drop-in such as `keyhole.service.d/override.conf` in any of them can replace `ExecStart`, plus `~/.config/environment.d/`, which can set `DISPLAY` for the user manager at the next login; on macOS `~/Library/LaunchAgents/` and `launchctl`, since a process that can talk to launchd can boot out keyhole's agent and bootstrap its own under the same label), and access to the keyring (on Linux through the session bus, on macOS the login keychain), which holds a 1Password service-account token when one is configured.

The daemon's own memory protection is described under State on disk. Being non-dumpable also stops same-user processes from perf-sampling the daemon or reading `/proc/<pid>/exe`. A sandbox should still deny the agent `perf_event_open` and other processes (a separate PID namespace), since backends are not hardened; Docker's and Podman's default seccomp profiles deny `perf_event_open` unless the container is privileged, has `CAP_SYS_ADMIN` or `CAP_PERFMON`, or runs with `seccomp=unconfined`. The keyring provider protects files and git, but not against an unsandboxed agent. Keyring items carry no per-app access control on either platform: Secret Service has none, and on macOS go-keyring writes and reads Keychain items by running `/usr/bin/security`, so the item's access list trusts that tool rather than keyhole and any same-user process can read the item with `security find-generic-password` without a prompt.

The endpoint token only lets a caller make tool calls the agent may make anyway; it stops other projects and processes from cross-calling. The data plane binds loopback only and checks Host and Origin against DNS rebinding.
