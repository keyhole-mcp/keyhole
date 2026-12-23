# Architecture

Current state of keyhole. Decisions and their rationale are recorded in [adr/](adr/README.md).

## Overview

```mermaid
flowchart LR
  subgraph project[Project]
    KJ[keyhole.json<br/>references only]
    HF[.mcp.json / .codex/config.toml / .cursor/mcp.json<br/>localhost URL + token]
  end
  CLI[keyhole CLI]
  subgraph daemon[keyhole daemon]
    CTL[control API<br/>Unix socket]
    GATE[approval gate]
    RES[secret resolver<br/>TTL cache]
    DP[data plane<br/>127.0.0.1:7317]
    EP[proxy endpoints<br/>one per profile+server]
    BI[built-in keyhole server<br/>one per profile]
    MGR[backend manager]
    ST[(profiles.json)]
  end
  PM[(1Password / OS keyring)]
  H[Harness<br/>Claude Code, Codex, Cursor]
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
  DP --> BI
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
  C->>C: read keyhole.json (none: no servers), validate
  C->>D: GET /v1/profiles (harnesses applied before)
  C->>D: PUT /v1/profiles/{id} (project dir, spec)
  D->>D: validate (400), canonicalize project dir (409 if the id belongs to another dir), diff against stored spec
  loop each local server and each server with references
    alt a reference's scheme has no enabled provider
      D->>D: status error, no dialog
    else every scheme has a provider
      D->>G: Check(profile, server, spec hash, executable sha256)
      alt remembered
        G-->>D: approved
      else new or changed
        G->>U: show command, executable, references (no values)
        U-->>G: allow or deny
        G-->>D: approved, denied or auto-denied
      end
    end
  end
  D->>S: store unresolved spec and token (token kept on re-apply)
  D->>D: swap in endpoints of added and changed servers, close the old endpoints and stop the backends of removed and changed ones
  D-->>C: per server status, URL, Authorization header (the built-in keyhole server included), previously managed names per harness
  C->>C: make git ignore the harness files, then merge entries into all of them or none
  C->>D: PUT /v1/profiles/{id}/harnesses (emitted names per harness)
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

Both handler kinds serve the same per-endpoint MCP server. For the server name `keyhole` the endpoint is the profile's [built-in server](#built-in-server), which answers itself: no `Acquire`, gate, secret or backend. `Acquire` runs for every forwarded request; sessions are never cached across requests, so a crashed or idle-stopped backend reconnects transparently. Tools, prompts, resources and templates are mirrored from the backend and re-synced when it reports a list change.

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

Every value is a `secrets.Value` that prints as `[REDACTED]`. Plaintext exists only in:

- the provider's own code;
- the in-memory resolver cache;
- child environment assembly (`spec.Resolve`), and thus the backend process;
- the HTTP header injection transport;
- `upstream.Connect`, which reveals the backend URL for the transport, and `sanitize`/`urlSecretForms`, which reveal it to redact it from errors;
- `Resolved.SharedKey`, which hashes revealed values;
- the 1Password service-account token, which `keyring.Lookup` hands to `onepassword.TokenLookup` as a string;
- `keyhole secret test`, which reveals a value only to print its length.

Rules that follow from this:

- Errors and logs never contain values. Upstream errors that could embed a secret-bearing URL are sanitized.
- Secrets are resolved at backend spawn; a rotated secret takes effect on the next spawn.
- Approvals live in memory only.
- Secrets belong in `env`, never in `args`: resolved `args` are part of the backend's command line, which every local user can read through `/proc/<pid>/cmdline` and `ps` (Linux without `hidepid`).
- Backend stderr is the exception to "never logged" for secrets a backend prints itself; see State on disk.

## State on disk

| Location | Content |
| --- | --- |
| Config (`$XDG_CONFIG_HOME/keyhole/config.toml`; macOS `~/Library/Application Support/keyhole/`) | Daemon configuration, no secrets. |
| State (`$XDG_STATE_HOME/keyhole/profiles.json`; macOS same support directory) | Per profile: project directory, unresolved spec with references only, endpoint token, harnesses with the server names managed in each one's file, last used. Directory 0700, file 0600, atomic writes. |
| Runtime (`$XDG_RUNTIME_DIR/keyhole/control.sock`; macOS same support directory) | Control socket, directory 0700, socket 0600, peer uid checked. |
| Project | `keyhole.json` (committed) and the generated harness files (ignored by git; localhost URLs and the endpoint token only). A harness file written with `--out` outside the project is ignored through the `info/exclude` of the git repository it is in, if any. |
| Service files | systemd user unit or launchd plist holding the executable path and `PATH`. |

keyhole never writes approvals, resolved secrets or backend state to disk. The one leak path is backend stderr: keyhole logs each line a backend writes to stderr at info level, with the server name, to the daemon log (journald on Linux, `~/Library/Logs/keyhole.log` on macOS). A secret a backend prints to stderr therefore ends up in that log on disk. Set `log_level = "warn"` to drop backend stderr.

### Daemon memory

The daemon hardens itself at startup (`internal/harden`), before any secret is resolved:

- Both platforms: `RLIMIT_CORE=0`.
- Linux: non-dumpable, so same-user processes cannot read its memory or cached secrets through ptrace, `/proc/<pid>/mem` or a core file. This also stops them from perf-sampling the daemon or reading `/proc/<pid>/exe`.
- macOS: `PT_DENY_ATTACH`, which blocks ptrace attach only, not `task_for_pid`-based readers (a debugger with Developer Tools access, or root).

Still exposed: root, backend environments (sandbox tier), swap (use encrypted swap or zram) and unzeroed expired values in Go memory. `kernel.yama.ptrace_scope=1` is optional extra hardening.

## Components

### Core

- `cmd/keyhole`: single binary with a cobra root command (`--version`); one file per subcommand. `keyhole daemon` installs a JSON `slog` handler on stderr at `log_level` as the process default logger, so every package logs JSON.
- `internal/version`: build version injected with ldflags.
- `internal/paths`: platform config, state and runtime directories.
- `internal/config`: daemon TOML config with defaults and validation. `[notifications] desktop` (default true) turns desktop notifications for security events on or off; the event list and log lines stay either way.
- `internal/subst`: parses and expands `${scheme:ref}` secret references (single pass, `$${` escape).
- `internal/spec`: `keyhole.json` model (parse, validate, canonical hash of the unresolved spec) and `Resolve`, which expands references and builds the child environment (allowlisted daemon env, then `envFrom`, then `env`). `envFrom` accepts only the schemes in `SetSchemes` (`op-env`), whose providers resolve whole sets (`secrets.SetProvider`); a test in each provider package keeps the two in step. `Resolved` prints only a secret-free summary.

### Secrets

- `internal/secrets`: redacted `Value`, provider registry (`Register`/`Build`), concurrency-safe TTL-cached `Resolver`, and an in-memory `Fake` for tests. `Resolver.Flush` clears the cache and calls `Flush` on every provider implementing `Flusher`.
- `internal/secrets/keyring`: registers the `keyring` scheme over the OS keyring (service `keyhole`); exports `Set` and `Lookup`.
- `internal/secrets/onepassword`: registers the `op` (vault items) and `op-env` (Environment variables, whole Environments) schemes over the 1Password SDK. Details below.

#### 1Password provider

- **Client.** Created lazily and shared by both schemes. Desktop-app auth needs a CGO build. The resolver cache (`timeouts.secret_cache`) answers repeat lookups without contacting 1Password.
- **Authorization.** 1Password authorizes the daemon process per account. The authorization lapses after 10 minutes of inactivity or when 1Password locks, and a restarted daemon is a new process.
- **One call at a time, with a deadline.** The SDK's desktop calls ignore their context and block in cgo while 1Password's prompt is open, and any desktop call may prompt: the SDK authorizes again inside a call once the authorization has lapsed. So with desktop auth the provider makes one 1Password call at a time, daemon-wide (client creation included, both schemes, every profile).
  - A caller waits, for the running call and for its own, at most until its deadline: the earlier of its context's end and `timeouts.approval` after it started waiting. At the deadline it returns its context error, or "1Password did not answer within <time>; if it shows a prompt, answer it".
  - The call runs on in the background and keeps the gate. Until it returns, every other 1Password call, including callers already waiting, fails at once with "1Password is waiting for an answer to an earlier prompt; approve it in 1Password", so a stuck prompt never causes a second one.
  - A late result counts: a client created late is cached, and a late denial starts the cooldown. A late call's value is discarded; the provider's callbacks return their results instead of writing to the caller's variables.
  - Service-account calls never prompt and honour their context: they run concurrently with the deadline as their context's, and only their client creation is serialized.
- **Prompt log line.** Each desktop-auth client creation, and each call on a client unused for 9.5 minutes (1Password's authorization lapses after 10 idle minutes), logs one info line, `asking 1Password to authorize keyhole`, with the reference scheme (`op` or `op-env`) and no reference or value.
  - Either normally makes 1Password prompt; a creation within 1Password's authorization window (for example the retry after a transient error) may not. A recently used client, the denial cooldown and service-account auth log nothing. After a lock, the next call shows 1Password's unlock prompt without a line, then fails; the retry's creation logs the line.
  - On Linux 1Password cannot read the non-dumpable daemon's `/proc/<pid>/exe`, so its prompt shows "Unknown Application" for the service and the terminal app when the daemon runs from a terminal (ADR 0012). The log line lets the user match the prompt to keyhole.
  - The daemon sets `onepassword.PromptHint` to `HardenedPromptHint(runtime.GOOS)`, so on Linux the line also carries a `hint` attribute saying so; the unhardened CLI (`keyhole secret test`) sets no hint.
- **Denial cooldown.** A failed creation is not cached, except when the user denied the desktop app's authorization prompt, in a creation or in a call that re-authorized (a call's error counts only when it is about authorization, so an item's "access denied" does not). That denial drops the client and is remembered for 60 s on the one shared client:
  - It applies only with `auth = "desktop"`, never to an error wrapping `context.Canceled` or `context.DeadlineExceeded`, and also when the answer arrives after the caller gave up. Denials are recognised as described under Retry.
  - During the cooldown, every 1Password lookup (`op` and `op-env`, every profile) that the resolver cache does not answer returns the denial at once ("1Password authorization was denied; keyhole asks again after <time>") without creating a client, so requests do not prompt again.
  - A caller whose deadline ended before its turn, or as the gate freed, returns without making a call.
  - `Resolver.Flush` (`keyhole status --flush-secrets`) forgets the denial through the `secrets.Flusher` interface.
- **Retry.** A call that fails with anything other than a permanent error drops the client if it is still the cached one (generation compare, so concurrent service-account failures recreate it once) and is retried once with a new client, unless the caller's deadline has ended; the retry's error is returned.
  - Permanent errors: a reference, item, field or Environment that is missing, ambiguous or invalid (an "invalid" error counts only when it names a reference, secret, item, vault, field, section, Environment or variable); a rate limit; a cancelled caller; the user denying 1Password's authorization prompt (a socket or file "permission denied" is not a denial).
  - Errors are recognised from the SDK's typed errors and the core's message text; unrecognised errors count as connection errors.
  - A stopped, locked or restarted 1Password app therefore fails only the servers resolving 1Password references, and a later connection recovers without a daemon restart. A client that a lock invalidated fails with a short "invalid" error naming none of those things, so it is replaced.
- **Errors.** The Resolver's wrapper names the reference, so the provider's own errors (both schemes) do not repeat it.

How a 1Password lookup proceeds:

```mermaid
flowchart TD
  L[1Password lookup<br/>not answered by the resolver cache] --> SA{desktop auth?}
  SA -- no --> CC
  SA -- yes --> ST{earlier call abandoned<br/>and still running?}
  ST -- yes --> WE[fail at once:<br/>waiting for an answer to an earlier prompt]
  ST -- no --> GATE[wait for the one-call gate<br/>until the deadline] --> CC{cached client?}
  GATE -. deadline passes .-> GE[return context error or no answer,<br/>no call made]
  CC -- yes --> CALL[SDK call<br/>desktop, idle 9.5 min: log the prompt line]
  CC -- no --> DN{denial remembered<br/>and under 60 s old?}
  DN -- yes --> ED[fail at once:<br/>authorization was denied; asks again after time]
  DN -- no --> NEW[create client<br/>service account: read token from the keyring<br/>desktop auth: log 'asking 1Password to authorize keyhole']
  NEW -- user denied the prompt --> REM[remember denial for 60 s] --> ED
  NEW -- other error --> FAIL[return error,<br/>no client cached]
  NEW -- ok --> CALL
  CALL -- ok --> OK[value]
  CALL -- user denied an authorization prompt --> REM
  CALL -- permanent error --> PERM[return error,<br/>client stays cached]
  CALL -- other error --> DROP[drop the client if still cached<br/>generation compare] --> RETRY[retry once with a new client] --> RES[return the retry's result]
  NEW -. deadline passes .-> AB[caller returns: context error or no answer;<br/>the call runs on and holds the gate,<br/>its late client or denial still counts]
  CALL -. deadline passes .-> AB
```

### Approval

`internal/approval`: approval gate, kept in memory, keyed by profile, server, spec hash and executable sha256.

- Required for every stdio server and for any server with references.
- The executable hash is cached per path and recomputed whenever the file's device, inode, size, mtime or ctime changes.
- Native GUI dialogs (`/usr/bin/osascript`; on Linux `zenity` or `kdialog`), a headless CLI queue, and a rate limit after repeated denials.
- Dialog content (ADR 0027): `Request.Dialog` builds a headline (`Allow "<server>" to start[ with secrets]?`), label/value rows (Project, Profile, URL, Command, Args, Cwd, Runs, Env, Headers, envFrom, Secrets; empty rows left out except Secrets; a list item that cleans to nothing shows as `""`) and warnings, which come after the rows (on macOS before them, see below). Every dynamic part is cleaned once there: only printable runes, blank-rendering and separator runes dropped, at most 200 runes per value and 20 items per list, with a warning when anything is hidden. Renderers only escape for their format: `Pango` for zenity (`& < > ' "`), `Qt` for kdialog (`html.EscapeString`, then leading, trailing and repeated spaces in values as `&nbsp;` so they stay visible), `Plain` for `DialogText`, and `macDetails` for macOS: the warnings, then the rows aligned as in `Plain`. zenity runs with `--icon-name=dialog-warning --default-cancel --ok-label=Allow --cancel-label=Deny`; kdialog with `--warningyesno --yes-label Allow --no-label Deny` (no default option); macOS runs a constant AppleScriptObjC script (`alertScript`) in `/usr/bin/osascript`, with the headline and `macDetails` as argv items after `--`. It shows an `NSAlert` with the headline as its message and the details in a monospace `NSTextView` that never wraps and scrolls both ways, so leading spaces stay and no value can start a line. Text runs left to right and every details line starts with U+200E, so a line starting with a right-to-left value is not laid out off screen. Deny is the first button, so it is the default; Allow prints `button returned:Allow`, Deny raises -128.
- On Linux zenity is tried first, kdialog second, except when `XDG_CURRENT_DESKTOP` (a colon-separated list) names `KDE`: then kdialog first. The choice is between root-owned tools only, so it is not a trust decision.
- `State` reads a request's state without asking: approved, in flight, denials of that exact request and of any variant of the server, auto-denied (not approved, and the limit of `Check` reached) and `max_denials`, and the last attempt that ended without an answer (no GUI, timeout) until an answer or a revoke clears it.
- On Linux, `zenity`, `kdialog` and `systemctl` are looked up only in `/usr/bin`, `/bin`, `/usr/local/bin` and `/run/current-system/sw/bin`, never on `PATH`. A candidate is used only if, after resolving symlinks, the file and its directory are owned by root and not group or world writable. If none qualifies: `ErrNoGUI`, naming the directories searched.
- Dialog environment: each dialog reads `DISPLAY`, `WAYLAND_DISPLAY`, `XAUTHORITY` and `XDG_CURRENT_DESKTOP` from `systemctl --user show-environment` (2 s timeout; shell-quoted values skipped). Non-empty values override the daemon's own environment, which is the fallback when systemctl fails. `XDG_RUNTIME_DIR` and `DBUS_SESSION_BUS_ADDRESS` always come from the daemon's own environment. The merged values decide whether a display exists (else `ErrNoGUI`) and form the dialog process environment.

### Backends and proxying

- `internal/upstream`: `Connect` starts a stdio backend (approved executable, resolved env, each stderr line logged at info with the server name) or dials a Streamable HTTP backend with injected secret headers, as an MCP client. It relays elicitation, progress and list-changed callbacks to `Handlers` and advertises no roots or sampling capability. The protocol version is negotiated; elicitation works on both pushed and multi-round-trip generations.
- `internal/backend`: `Manager` owns upstream backends.
  - `Acquire` checks the approval gate (every call, per profile), resolves secrets and connects lazily, one connect for concurrent callers.
  - Backends are private per (profile, server). Specs with `shared` are keyed by their resolved content and shared across profiles.
  - `InFlight` attributes elicitation (only when exactly one call runs) and progress (by token) to callers; list-changed fans out to listeners.
  - `StopServer`/`StopProfile` stop a server's or profile's backends; shared backends stop when no profile holds them.
  - Idle backends (no calls for the idle timeout) are stopped by a 30 s sweep.
  - A crashed backend, or one whose connect failed, reconnects on the next `Acquire` after a backoff of 1 s, 2 s, 4 s ... 30 s. The backoff restarts from 1 s after a connection that stayed up 30 s.
  - `Backend.Err` wraps upstream errors as `server <name>: ...` without the backend URL.
  - Each server's last failure is kept for `Manager.State` until its next successful `Acquire` or until `StopServer`/`StopProfile` covers it: a failed `Acquire` other than the gate's (secret resolution, connect, a missing command), unless a stop covered the key while it was starting, and a crash, which `watch` records on every key holding or listening on the slot, each as `server <its own name> exited unexpectedly`. A successful `Acquire` on a shared slot also clears the crash records of the other keys using it. `State` also reports, from the slot the key last used (the shared slot for a shared server), whether it runs, its last use and how long the next `Acquire` would wait for the backoff.
  - A failed `Acquire` (gate denial, secret resolution, connect) is logged as a `backend start failed` warning with `server`, `profile` and the error (reference and variable names, never values; upstream errors sanitized), at most once per 30 s for the same profile, server and message. A cancelled caller or a closed manager is not logged.
  - `Close` stops all backends in parallel and waits at most 30 s.
- `internal/proxy`: `Endpoint`, the MCP server for one (profile, server).
  - Mirrors the backend's tools, prompts, resources and templates: synced on list requests without a cursor, before the first call, and in the background on upstream list-changed.
  - Forwards `tools/call`, `prompts/get` and `resources/read`, acquiring the backend per request.
  - Upstream elicitation is returned downstream as an input request (`e1`) with a random 128-bit request state. The parked upstream call resumes on the matching retry (same method and name, single use) and is cancelled after the elicitation TTL, when its request fails, or on `Close`. Clients without the elicitation capability get a decline.
  - Progress is relayed under a fresh upstream token. Downstream cancellation cancels the upstream call. Upstream errors pass through `Backend.Err`.

Backend lifecycle (per backend in `internal/backend`):

```mermaid
stateDiagram-v2
  [*] --> Stopped
  Stopped --> Connecting: Acquire passed the gate check
  Connecting --> Stopped: secret resolution failed (no backoff)
  Connecting --> Running: connected
  Connecting --> Backoff: connect failed
  Running --> Stopped: idle timeout (30 s sweep), StopServer, StopProfile
  Running --> Backoff: crashed
  Backoff --> Connecting: next Acquire after 1 s, 2 s, 4 s ... 30 s
  Running --> [*]: Close
```

A gate denial fails `Acquire` before the backend is touched, so it never backs off either. A failed resolution adds no failure, but a backoff already running still applies to the next `Acquire`. A connect that fails because the caller cancelled is not counted as a failure.

### Data plane

`internal/dataplane`: `NewHandler` serves `/p/{profile}/{server}/mcp` for each `Endpoint` (anything with `Server() *mcp.Server`: a proxy endpoint or the built-in server) found through a `Registry` (`Lookup`, `Touch`).

- `Listen` binds the listen address. Config validation and `Listen` reject anything but `localhost` or a loopback IP; an address in use is reported with a hint. `ServeListener`/`Serve` serve until context cancel.
- Request checks and routing follow the [Request flow](#request-flow). Accepted Host values: the listen address, `localhost:<port>` or `127.0.0.1:<port>`. Accepted Origin: absent, `http://localhost:<port>` or `http://127.0.0.1:<port>`. The bearer token is compared in constant time against the profile's token.
- Handlers are cached per endpoint, replaced when the registry returns a new endpoint, and evicted when the endpoint is gone.
- Stateful sessions close after 10 minutes idle; cancelling a stateless request cancels the upstream call.
- Every authenticated request touches the profile.

### Built-in server

`internal/builtin`: `New(profileID, State)` builds the MCP server that the daemon serves as `keyhole` for every live profile, the name `spec.ReservedName`. `State` is the read-only view it gets of the daemon: the enabled schemes, the profile's stored spec, project dir and last apply, `approval.headless`, the daemon's command lookup (`exec.LookPath`, so the daemon's PATH), and per server the approval and backend facts (`Facts`). It never gets the token, a secret value or another profile. It starts no process, resolves no secret and never asks the approval gate; it only reads the gate's state.

The server's `instructions` (`builtin.Instructions`, in the initialize result, which Claude Code puts in the system prompt even while it defers the tools) say that keyhole manages the project's MCP servers, to call `bootstrap` and edit `keyhole.json` to change them, and never to add servers to the harness files or run `claude mcp add` or `codex mcp add`, which bypasses the gate and puts any secrets those servers need in plain text (`apply` merges only its own entries, so such servers would stay), and to call `status` when a server fails or is missing. Every tool returns the same information as text content and as structured content, because some clients (Claude Code) show only `structuredContent` when it is present.

- `bootstrap` (no arguments): Markdown from the embedded `bootstrap.md` template, with the `keyhole.json` format, the reference schemes marked enabled or not (with their `[providers.<table>]`), how the user stores a value, examples, the server names in the stored spec, and the workflow. Structured content: the same Markdown (`guide`), schemes and server names. A test runs every JSON example through `spec.Parse` and `Validate`.
- `validate` (`spec`: the `keyhole.json` text, at most 1 MiB): `spec.Parse` and `Validate` as `apply` runs them (`errors`, `ok`); then per server a missing provider (`MissingProvider`, the same message `apply` reports) and a command not found on the daemon's PATH (bare names and absolute paths; relative paths depend on `cwd` at start and are not checked) (`problems`); then `profile.Diff` against the stored spec (`added`, `changed`, `removed`) and the added or changed servers that need approval and have no problem (`approvals`); `next` says what to do next. It reads no files, changes no state and never checks whether a reference exists.
- `status` (no arguments): the daemon version, enabled schemes with their config table names (never table contents), `approval.headless` and what it means (`headlessMeaning`), the project dir and when the spec was last applied, a reminder that only the applied spec counts (`note`), a pointer to `bootstrap` when the project has no servers (`next`), and per server of the stored spec its kind, `shared`, reference strings, running and last used, and a state with a message and next step. The daemon's `Facts` builds the server's approval request as `Acquire` does (`approval.NewRequest`, hashing the executable through the gate's cache) and reads `Gate.State`, the CLI queue's pending id and `Manager.State`; nothing is asked, started or resolved. The first matching state wins: `name conflict` (a stored user server named `keyhole`), `provider missing`, `failing` (the request cannot be built, e.g. command not found; the advice about the daemon's PATH only when `exec.ErrNotFound` says a bare command was not found), `waiting for approval` (the pending CLI id when the CLI queue holds this profile's request for the stored spec of this server; otherwise a dialog or, in `cli` mode, a request waiting behind an earlier one, with `keyhole approvals list` as the next step), `auto-denied`, `denied` (denials of the current request, not approved), `failing` (the manager's recorded failure, with time and remaining backoff), `needs approval` (not approved since the daemon started; when the last attempt found no GUI or timed out, the message and next step say so instead of promising a dialog), `ready`.

### Profiles and control

- `internal/profile`: `Store` keeps profiles (project dir, unresolved spec with secret references only, endpoint token, managed server names per harness, last used/updated) in one JSON file (dir 0700, file 0600, atomic tmp+fsync+rename).
  - `Open` fails on an unparseable file and reads the older format with one `harness` and its `managed` names; `Get`/`List` return deep copies.
  - `Touch` updates memory and persists at most once a minute; `Flush` persists pending touches.
  - The id is `<sanitized basename, <=32 chars>-<8 hex of sha256(realpath)>`.
  - `Diff` compares specs by server hash.
  - `Prunable` is true when the project dir is gone (stat reports it missing; any other stat error keeps the profile and logs a warning) or unused longer than the max age.
  - The token is an endpoint credential and is never logged.
- `internal/control`: control API, HTTP/JSON over the Unix socket `<runtime>/control.sock` (dir 0700, socket 0600).
  - Every accepted connection is checked with `SO_PEERCRED` (Linux) or `LOCAL_PEERCRED` (macOS) and closed unless the peer uid is the daemon's.
  - A stale socket is replaced only if it is a socket nobody serves.
  - Bodies are limited to 1 MiB, unknown JSON fields are rejected, errors are `{"error": "..."}`, unknown routes 404.
  - `Client` wraps every route. A missing or refusing socket yields `ErrDaemonDown` with start instructions. `Apply` has no timeout of its own because it waits on approval dialogs.

| Route | Purpose |
| --- | --- |
| `PUT /v1/profiles/{id}` | Apply; `id` must be the profile id of `projectDir`. |
| `PUT /v1/profiles/{id}/harnesses` | JSON object: harness name to the names emitted into its file. Harnesses not in it keep their names. |
| `DELETE /v1/profiles/{id}` | Remove a profile. |
| `GET /v1/profiles` | List profiles. |
| `GET /v1/status` | Profiles, backends, providers, pending approvals, unacknowledged security events and the number dropped. |
| `POST /v1/events/ack` | `{"upTo": id}`: acknowledge the security events with ID up to `id`. |
| `POST /v1/secrets/flush` | Flush the secret cache. |
| `POST /v1/prune` | Prune; returns removed ids. |
| `GET /v1/approvals` | Approved and pending. |
| `DELETE /v1/approvals/{profile}/{server}` | Revoke and stop the backend; 404 for an unknown profile or server. |
| `POST /v1/approvals/pending/{id}/approve`, `/deny` | 403 unless `approval.headless = "cli"`. |

### Security events

- `internal/events`: the `Recorder` gets every security event through an `events.ReportFunc`, which the daemon passes to each source. Before recording, the daemon fills in the profile's project directory and, for an auto-deny, `max_denials`.
- Sources:
  - `control` (`ListenReport`): a peer of another uid (`control_other_user`, with the uid), or one whose credentials cannot be read (`control_peer_unknown`).
  - `dataplane` (`WithReport`): a foreign Host or Origin (`dataplane_forbidden`), and a wrong token for an existing endpoint (`dataplane_bad_token`). A missing token and an unknown profile are not reported.
  - `upstream` (`Handlers.RedirectRefused`, through `backend`): a refused cross-origin redirect (`redirect_refused`).
  - `backend.Manager.Acquire`: a start refused with `ErrAutoDenied` (`auto_denied`). `keyhole apply` does not report it.
- Events carry the kind, profile, server, project and a short summary and body (`events.Text`), never a secret value, token, header value or URL.
- Repeats of the same kind, profile and server (for `control_other_user`, the same uid) merge into one entry with a count and get a new, higher ID. `Ack(upTo)` therefore keeps a repeat that arrived after `keyhole status` printed. At most 100 entries are kept; the oldest are dropped and counted. The list is memory-only.
- A desktop notification is shown at most once per kind, profile and server (for `control_other_user`, per uid) per 10 minutes, and `auto_denied` once per profile and server per daemon run. Notifications go through a 16-entry queue to one sender goroutine with a 5 s timeout, so `Report` never blocks. When the queue is full, the notification is dropped and the event stays listed. A failing notifier is logged at debug level once per streak of failures.
- Control-socket and auto-deny events are already logged where they happen. For the other kinds, the recorder writes one `security event` warning per key per 10 minutes.
- `internal/notify`:
  - Linux calls `org.freedesktop.Notifications.Notify` with app `keyhole` and icon `dialog-warning`. It uses a fresh `godbus` connection to the daemon's own `DBUS_SESSION_BUS_ADDRESS`, never one taken from the systemd user manager.
  - Urgency is critical for the control-socket and `dataplane_forbidden` events, except a root peer (most often the user's own `sudo`, with its own text). It is normal for the others.
  - The body is escaped when the server lists the `body-markup` capability, or when its capabilities cannot be read. Otherwise it is sent as is, since a server that does not render markup would show the escapes.
  - macOS runs `/usr/bin/osascript` with `display notification` and the texts as argv.
  - With `[notifications] desktop = false`, no notifier is used.

### Daemon

`internal/daemon`: `Run` wires everything together.

Start:

```mermaid
flowchart LR
  S1[build resolver<br/>configured providers] --> S2[approval gate<br/>dialog, CLI queue<br/>or error] --> S3[backend manager] --> S4[open profile store<br/>state/profiles.json]
  S4 --> S5[bind data plane<br/>URLs use the<br/>bound address] --> S6[bind control socket] --> S7[endpoints of every<br/>stored profile] --> S8[prune] --> S9[serve,<br/>prune hourly] --> S10[READY=1<br/>to systemd, Linux]
```

Shutdown, on context cancel:

```mermaid
flowchart LR
  T1[STOPPING=1] --> T2[stop data plane and<br/>control servers; closing the<br/>listener removes the socket] --> T3[refuse mutations with 503,<br/>wait for running ones] --> T4[close endpoints] --> T5[flush the store] --> T6[close the manager]
```

The approval gate uses the native dialog; without a GUI, the CLI queue when `approval.headless = "cli"`, else an error.

The 1Password service-account token is read from the keyring each time a 1Password client is created, not at start.

Apply follows the [Apply flow](#apply-flow). Details the diagram leaves out:

- The canonical project dir (symlinks resolved) is stored, used for backends and shown in the dialog. Apply answers 400 on an invalid spec and 409 when the stored profile of that id belongs to another project dir.
- A server with a reference whose scheme has no enabled provider gets status `error` without a dialog: `server <name> uses <ref> but no provider for scheme "<scheme>" is enabled; enable [providers.<table>] in the daemon config` (`builtin.MissingProvider`), where `config.ProviderTable` maps `op` and `op-env` to `onepassword` and `keyring` to `keyring`.
- `keyhole` is reserved (`spec.Validate` rejects it). Every applied profile, an empty spec included, gets the built-in server with status `ready`, its URL and header, and the client emits it like any server. Every stored profile gets it at start too. A stored spec from before the reservation with a user server named `keyhole` loses that name to the built-in server: the user's server is not served, the daemon logs a warning, and the next apply fails until it is renamed.
- Remote servers without references skip the gate. Server status is `ready`, `denied` (also when auto-denied), or `error` with the message.
- Every server gets `http://<listen>/p/<id>/<name>/mcp` and `Authorization: Bearer <token>`, a denied one too.

Prune runs at start, hourly and on request. It removes profiles whose project dir is gone or that were unused for `prune_after`: close endpoints, stop backends, delete. Mutations (apply, remove, harnesses, prune) are refused with 503 once shutdown begins.

### Hardening and service

- `internal/harden`: `Process()`, called first in `keyhole daemon`. Linux: `prctl(PR_SET_DUMPABLE, 0)` and `RLIMIT_CORE=0`. macOS: `PT_DENY_ATTACH` and `RLIMIT_CORE=0`. Other platforms: `errors.ErrUnsupported`. Failure is fatal. Dumpable resets on execve, so backends are unaffected.
- `internal/service`: `Render`, `Install`, `Uninstall`, `Status` for the daemon service; the CLI is `keyhole service install|uninstall|status`. Files are 0644 and hold only the executable path and PATH. Home directory lookup failures are errors. Commands run through injectable `Options`; other platforms return `errors.ErrUnsupported`.
  - Linux writes the systemd user unit: `Type=notify`, `Restart=on-failure`, `LimitCORE=0`, `Environment=PATH=` captured at install (absolute entries only; control characters in the executable or PATH are refused), `ExecStart` quoted per systemd rules. It runs `systemctl --user daemon-reload` and `enable --now`, plus `restart` whenever the unit already existed, and prints the `import-environment` hint when `show-environment` lacks `DISPLAY` and `WAYLAND_DISPLAY`.
  - macOS writes `~/Library/LaunchAgents/io.github.keyhole-mcp.keyhole.plist` (XML-escaped, PATH in `EnvironmentVariables`, core limit 0 in `SoftResourceLimits`/`HardResourceLimits`, logs to `~/Library/Logs/keyhole.log`). If the agent is not loaded it runs `launchctl bootstrap`; if it is loaded and the plist changed, `bootout` then `bootstrap`; if it is loaded and unchanged, `kickstart -k`. Uninstall always runs `bootout` and tolerates "not loaded".

### Harness emitters

`internal/harness`: `Emitter` interface (`Name`, `DefaultPath`, `Detect`, `Write`), registry (`Register`/`Get`; emitter packages register in `init`, so callers import them for side effects), optional `Warner`, and shared helpers. Emitted files contain only localhost URLs and the endpoint token.

- `Detect(projectDir)`: the registered emitters whose own `Detect` recognizes the project: `.claude/` or `.mcp.json` (Claude Code), `.codex/` (Codex), `.cursor/` (Cursor). `keyhole apply --harness auto`, the default, writes those and the ones stored in the project's profile, or `claude-code` when there is none of either. The client resolves this; the daemon only stores harness names.
- `apply` and `remove` change all chosen files or none (`cmd/keyhole/harness.go`): an error, also from recording the names, restores the files already written. Harnesses not chosen keep their stored names. Both commands refuse a daemon that does not report `harnesses`, one still running from before an upgrade.
- `Merge`: name validation, foreign-entry check, stale managed removal. A name present in the file but not managed by keyhole yields `ErrForeignEntry` unless forced or its `url` is the endpoint about to be written (for `keyhole`, the built-in server's name, the message says so); unparseable files are left untouched.
- `WriteMCPServersJSON`: `Merge` into the `mcpServers` object of a JSON file, for the Claude Code and Cursor emitters. Other content is kept, but not key order; a file that is not a single JSON object is an error.
- `WriteFileAtomic`: temp + rename, file 0600, dir 0700, no rewrite when identical.
- `EnsureGitignored`: appends `/<path>` to the project's `.gitignore`; `ErrTracked` when git tracks the file.
- `EnsureExcluded`, for a file outside the project:
  - Finds the work tree containing it from its nearest existing directory, with symlinks resolved, and appends `/<path>` (glob characters escaped) once to the file that `git rev-parse --git-path info/exclude` names, which is the common one in a linked worktree.
  - Errors when git still does not ignore the file afterwards, which happens when a `!` rule in a `.gitignore` overrides it; `ErrTracked` when git tracks the file.
  - No-op outside a work tree, including inside `.git`.
- How both git helpers run git: with `LC_ALL=C`; with the path taken literally (`./<path>` for `check-ignore`, `--literal-pathspecs` for the tracked check); without any `GIT_*_PATHSPECS` variable; and without the inherited variables that tie it to another repository or change repository discovery (git's `rev-parse --local-env-vars` list plus `GIT_NAMESPACE` and `GIT_CEILING_DIRECTORIES`).
- `internal/harness/claudecode` merges `mcpServers.<name> = {type: http, url, headers}` into `.mcp.json`.
- `internal/harness/codex` merges `[mcp_servers.<name>]` (`url`, `http_headers`, `startup_timeout_sec = 90`) into `.codex/config.toml`, and warns that Codex only reads it in trusted projects. Comments and key order of that file are not preserved.
- `internal/harness/cursor` merges `mcpServers.<name> = {url, headers}` into `.cursor/mcp.json`.

### Tests

- `internal/testserver`, `internal/testutil`: MCP test backend (tools echo_env, argv0, cwd, ask_user, ask_twice, ask_user_push, slow, cancelled, client_caps, crash, add_tool; prompts greet, confirm; resource test://hello; `KEYHOLE_TESTSERVER_EXIT_DELAY_MS` delays its exit), a helper that builds it for tests, and `ShortTempDir` for unix socket paths that fit `sun_path` on macOS.
- `test/e2e`: end-to-end tests (build tag `integration`).
  - They build `keyhole` with `-tags integration` and the test server, and run the real daemon with an isolated `HOME` (plus `XDG_*` directories on Linux; on macOS the daemon's directory is under that `HOME`), below a short temp root that keeps the socket path within `sun_path`, on a free port.
  - They drive `apply`, a go-sdk client call, `remove` and SIGTERM shutdown.
  - The `[testing]` config table (`fake_approver`, `fake_provider`) is compiled in only with `-tags integration` (`internal/config/testing_integration.go`, wired in `cmd/keyhole/testing_integration.go`, with a startup warning); normal and release builds reject the table.

## Threat model

keyhole defends against secrets landing in files, git or backups, and against an agent (an LLM with shell access, possibly prompt-injected) reading or exfiltrating them.

```mermaid
flowchart TB
  subgraph A[Holds without a sandbox]
    A1[no secrets in any file]
    A2[secrets resolved only for specs approved in the native dialog]
    A3[harness file holds no secrets]
    A4[1Password desktop auth: per-app authorization for other processes]
  end
  subgraph B[Holds only with a sandbox]
    B1[backend env hidden from /proc and ps]
    B2[keyring items unreadable via secret-tool / security]
    B3[daemon binary, unit and state protected from tampering]
  end
```

### Without a sandbox

- No secrets in any file.
- Secrets are resolved only for user-approved specs, via the GUI gate. The gate covers every local server, with or without references, so a process that reaches the control socket cannot make the daemon spawn a command without a dialog. With `approval.headless = "cli"` it can approve pending requests itself.
- The harness file holds no secrets.
- With 1Password desktop auth, other processes cannot read the vault without 1Password's per-app authorization.
- The endpoint token also opens the profile's built-in `keyhole` server, which shows this profile's server names, reference strings and the diff of a draft spec against the stored one: nothing secret, and nothing of other profiles. Its `status` shows the same profile's approval states (denial counts, a pending CLI id) and failure messages, which name references and variables but never values. Its `validate` also tells the caller whether a command name is on the daemon's PATH and whether an executable file exists at an absolute path, which a same-user process could learn anyway, but a sandboxed agent otherwise might not.
- The endpoint token only lets a caller make tool calls the agent may make anyway; it stops other users and keeps one project's harness from calling another project's endpoint by accident. It does not stop a process of the same user, which can read every token from the state file (see the table below). The data plane binds loopback only and checks Host and Origin against DNS rebinding.

A determined same-UID, unsandboxed attacker can defeat any user-space daemon. In particular:

- **Security events.** Notifications and the `keyhole status` list report attacks from other users, web pages and remote servers. A process of the same user can acknowledge events through the control socket, so the list is not evidence against it.
- **Keyring items.** The keyring provider protects files and git, but not against an unsandboxed agent. Keyring items carry no per-app access control on either platform: the Secret Service API has none, and on macOS go-keyring writes and reads Keychain items by running `/usr/bin/security`, so the item's access list trusts that tool rather than keyhole, and any same-user process can read the item with `security find-generic-password` without a prompt. This includes a 1Password service-account token stored there, which gives its holder the service account's vault access without any prompt.
- **Backend environments** are readable through `/proc/<pid>/environ`. Backends are not hardened.
- **The control socket.** The peer-uid check limits it to the daemon's user, not to a trusted process of that user.

### With a sandbox

A sandbox adds: backend env hidden from `/proc/<pid>/environ`; keyring items unreadable via `secret-tool`/`security`; daemon binary, unit and state files protected from tampering. The agent itself needs none of what the sandbox denies: the loopback data plane only needs the endpoint URL and token from the harness file.

The sandbox must deny the agent:

| Deny | Why |
| --- | --- |
| The control socket (`$XDG_RUNTIME_DIR/keyhole/control.sock` on Linux, `~/Library/Application Support/keyhole/control.sock` on macOS) and the config and state directories | Applying, removing, revoking and approving (in `cli` mode) go through the socket. The config can switch on `cli` approval and providers, and extend the env allowlist; the state holds every profile's endpoint token. |
| Linux: the systemd user manager (all of `$XDG_RUNTIME_DIR/systemd/`, including its `private` socket) and the session bus (`$XDG_RUNTIME_DIR/bus`) | The dialog takes `DISPLAY`, `WAYLAND_DISPLAY` and `XAUTHORITY` from the user manager's environment (and `XDG_CURRENT_DESKTOP`, which only picks between the root-owned dialog tools), so a process that can run `systemctl --user set-environment` can point the dialog at a display it controls and approve it. The session bus is also the way to the keyring. |
| The keyring (Linux through the session bus, macOS the login keychain) | It holds `${keyring:…}` values and a 1Password service-account token when one is configured. |
| Writes to directories on the daemon's `PATH` (usually including `~/.local/bin`, `~/go/bin`, `/opt/homebrew/bin`) | Backend commands are found through that `PATH`. Pinning asks again when such a binary changes, but the dialog then shows the new path, or the same path with a new hash when the binary was overwritten in place, which is easy to approve by mistake. The dialog programs themselves come only from root-owned system directories, never from `PATH`. |
| Writes to the keyhole binary and service configuration | Linux: every writable directory that `systemd-analyze --user unit-paths` lists, including `~/.config/systemd/`, `~/.local/share/systemd/` and `$XDG_RUNTIME_DIR/systemd/`, since a drop-in such as `keyhole.service.d/override.conf` in any of them can replace `ExecStart`; plus `~/.config/environment.d/`, which can set `DISPLAY` for the user manager at the next login. macOS: `~/Library/LaunchAgents/` and `launchctl`, since a process that can talk to launchd can boot out keyhole's agent and bootstrap its own under the same label. |
| `perf_event_open` and other processes (a separate PID namespace) | Backends are not hardened. Docker's and Podman's default seccomp profiles deny `perf_event_open` unless the container is privileged, has `CAP_SYS_ADMIN` or `CAP_PERFMON`, or runs with `seccomp=unconfined`. |

The daemon's own memory protection is described under [Daemon memory](#daemon-memory).
