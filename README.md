# keyhole

Agent harnesses such as Claude Code and Codex start MCP servers themselves and want their secrets as plain environment variables or values in config files. Those files leak through git and backups, and the agent itself (an LLM with shell access, possibly prompt-injected) can read them and send them elsewhere.

keyhole is a user daemon plus a client CLI in one binary. A project commits a `keyhole.json` that holds only references such as `${op://Private/GitHub/token}`. The daemon resolves them from a password manager (1Password, the OS keyring) after you approve the server in a native dialog. It runs or proxies the MCP servers and serves each project as local Streamable HTTP endpoints. The client writes the harness config (`.mcp.json` for Claude Code, `.codex/config.toml` for Codex). That file contains only `127.0.0.1` URLs and an endpoint token, is gitignored, and never contains a secret.

Supported platforms: Linux and macOS (amd64, arm64).

## What keyhole guarantees

Agents run sandboxed only sometimes, so the guarantees come in two tiers.

| Tier | Guarantee |
| --- | --- |
| Without a sandbox | keyhole never writes secrets to disk, so none reaches a file, git or a backup. A secret is resolved only for a server spec you approved in a native dialog (any change to the spec asks again), and every local server needs that approval, with or without secret references. The generated harness file holds no secret. With 1Password, other processes cannot read the vault without 1Password's per-app authorization prompt. |
| Only with a sandbox | The backend's environment is hidden from `/proc/<pid>/environ` and `ps`. Keyring items cannot be read with `secret-tool` or `security`. The daemon binary, service unit and state files cannot be tampered with. |

The sandbox tier holds only if the sandbox also denies the agent the control socket, `$XDG_RUNTIME_DIR/keyhole/control.sock` on Linux and `~/Library/Application Support/keyhole/control.sock` on macOS, and keyhole's config and state directories. On Linux it must also deny the systemd user manager (`$XDG_RUNTIME_DIR/systemd/private`) and the session bus (`$XDG_RUNTIME_DIR/bus`): the approval dialog opens on the display named in the user manager's environment, so a process that can change that environment can send the dialog to a display it controls and click allow. Anything that can reach the socket can register a server spec, but every spawned process needs an approval dialog first, so the daemon does not start a command outside the sandbox unless you click allow. The exception is `approval.headless = "cli"`: any process of your user that reaches the socket can then approve pending requests itself. The dialog program is never taken from `PATH`: macOS runs `/usr/bin/osascript`, and Linux uses `zenity` or `kdialog` only from root-owned system directories. Backend commands are found through the daemon's `PATH`, though, which usually includes directories you own (`~/.local/bin`, `~/go/bin`, `/opt/homebrew/bin`). The sandbox should also deny the agent writes to those directories: a changed binary asks for approval again, but the dialog then shows the new path, or the same path with a new hash when the binary was overwritten in place, which is easy to approve by mistake. The loopback data plane only needs the endpoint URL and token from the harness file.

**Backend stderr is logged.** keyhole logs each line a backend writes to stderr at info level to the daemon log (journald on Linux, `~/Library/Logs/keyhole.log` on macOS). If a backend prints a secret to stderr, that secret ends up in the log on disk, so the "never writes secrets to disk" guarantee does not cover what a backend itself prints. Set `log_level = "warn"` to drop backend stderr.

The daemon disables core dumps (`RLIMIT_CORE=0`, also set in the service unit). On Linux it marks itself non-dumpable (`PR_SET_DUMPABLE=0`), so other processes of your user cannot read its memory or cached secrets through ptrace, `/proc/<pid>/mem` or a core file. On macOS it denies ptrace attach (`PT_DENY_ATTACH`), which stops debuggers that attach with ptrace; it does not stop tools that read memory through `task_for_pid`, such as a debugger granted Developer Tools access, or root. Not covered: root, backend process environments (sandbox tier above), and swap, so use encrypted swap or zram. The daemon does not zero expired cached values. On Linux, `kernel.yama.ptrace_scope=1` is optional system hardening. A determined, unsandboxed process running as your user can still defeat any user-space daemon by other means; against it the approval gate only stops opportunistic exfiltration. The keyring provider protects files and git, but not against an agent that is not sandboxed. 1Password is the recommended provider.

## Install

```
go install github.com/mahe-fi/keyhole/cmd/keyhole@latest
```

`go install` needs `CGO_ENABLED=1` and a C compiler for the 1Password desktop-app integration; without CGO that auth mode is unavailable. Release tarballs for linux and darwin (amd64, arm64) are built natively with CGO enabled and need nothing extra. To build from a checkout:

```
make build
./bin/keyhole --version
```

### Run the daemon at login

`keyhole service install` runs the daemon at login, using the binary you invoke it with (use an installed or built binary, not `go run`).

```
keyhole service install [-q]
keyhole service uninstall [-q]
keyhole service status
```

- Linux: writes `$XDG_CONFIG_HOME/systemd/user/keyhole.service` (default `~/.config/systemd/user`) and runs `systemctl --user enable --now keyhole.service`.
- macOS: writes `~/Library/LaunchAgents/fi.mahe.keyhole.plist` and loads it with `launchctl`. Daemon output goes to `~/Library/Logs/keyhole.log`.
- Reinstalling restarts the service so a new binary or `PATH` takes effect.
- The absolute entries of the `PATH` of the shell that runs `install` (empty and relative entries are dropped) are stored in the service, because service managers start with a minimal `PATH` and stdio backends such as `npx` or `uvx` would not be found. Reinstall after changing your `PATH`. `install` refuses an executable path or `PATH` containing control characters.
- On Linux the approval dialog needs `DISPLAY` or `WAYLAND_DISPLAY` in the systemd user environment. keyhole reads that environment (`systemctl --user show-environment`) at each dialog, so it works even when the service starts before the desktop session. Most desktops export these variables at login. If they are missing, `install` prints `systemctl --user import-environment DISPLAY WAYLAND_DISPLAY XAUTHORITY`; run it (or add it to your session startup). keyhole does not need a restart afterwards.

`keyhole daemon` runs the daemon in the foreground instead.

## Configure providers

The daemon reads `$XDG_CONFIG_HOME/keyhole/config.toml` (default `~/.config/keyhole/config.toml`) on Linux and `~/Library/Application Support/keyhole/config.toml` on macOS; `--config <path>` selects another file. A missing file means the defaults. The file never contains secrets, and unknown keys are an error.

```toml
listen = "127.0.0.1:7317"       # loopback only: 127.0.0.0/8, ::1 or localhost
prune_after = "720h"            # remove profiles unused this long
log_level = "info"              # "debug", "info", "warn" or "error"; "info" logs backend stderr lines to disk, "warn" drops them

[providers.keyring]
enabled = true                  # default

[providers.onepassword]
enabled = false                 # default
auth = "desktop"                # "desktop" or "service-account"
account = ""                    # 1Password account name (desktop auth)
service_account_token_keyring_account = ""   # keyring account holding the token

[env]
inherit = []                    # extra daemon env vars passed to children

[timeouts]
approval = "60s"                # how long an approval dialog waits
secret_cache = "5m"             # resolved secrets are cached in memory this long
backend_idle = "10m"            # idle backends are stopped
elicitation = "10m"             # parked elicitation requests expire

[approval]
headless = "deny"               # "deny" or "cli"
max_denials = 3                 # auto-deny after this many denials
```

### OS keyring

Enabled by default (Secret Service on Linux, Keychain on macOS; service name `keyhole`).

```
keyhole secret set github-token          # reads the value without echo
printf %s "$TOKEN" | keyhole secret set github-token --stdin
keyhole secret test '${keyring:github-token}'   # prints only the size
```

Reference it as `${keyring:github-token}`.

### 1Password

Not enabled by default. Desktop-app integration (needs the 1Password desktop app, unlocked, with the SDK integration turned on, and a CGO build):

```toml
[providers.onepassword]
enabled = true
auth = "desktop"
account = "my-account-name"
```

Service account: store the token in the keyring and point the config at it.

```
keyhole secret set op-service-account
```

```toml
[providers.onepassword]
enabled = true
auth = "service-account"
service_account_token_keyring_account = "op-service-account"
```

Check a reference without starting a server: `keyhole secret test '${op://Private/GitHub/token}'`.

1Password asks to authorize the keyhole daemon process for the account. On Linux the prompt does not say "keyhole": as an installed service it shows "Unknown Application", and when you run `keyhole daemon` from a terminal it names the terminal app (for example Konsole). The daemon is non-dumpable (see [What keyhole guarantees](#what-keyhole-guarantees)), so 1Password cannot read its executable path (`/proc/<pid>/exe`) to name it. You can tell the prompt is keyhole's because it appears right after keyhole's own approval dialog or a request to a server that uses an `op://` or `op-env:` reference, and the daemon log has the line `asking 1Password to authorize keyhole` (with the reference scheme and, on Linux, a hint about the prompt's name) at the same moment. The daemon logs that line at info, the default `log_level`, each time it opens a new 1Password connection, which normally makes 1Password prompt (one opened while 1Password still authorizes the daemon does not); with `log_level = "warn"` the line is not shown. `keyhole secret test` runs in the unhardened CLI, so its prompt names keyhole. That authorization ends after 10 minutes of inactivity or when 1Password locks, and a restarted daemon is a new process that asks again. keyhole caches resolved values in memory for `timeouts.secret_cache` (default `5m`), so repeat lookups within that time do not contact 1Password.

If the 1Password app is not running, locked, or restarted, only the servers that need a 1Password reference fail, with an error naming the reference. The next connection tries again with a new 1Password client; the daemon needs no restart. If you deny the 1Password desktop app's own authorization prompt, keyhole stops asking for 60 seconds. The daemon has one 1Password authorization, so within that time every 1Password lookup (`op` and `op-env`, in every project) fails at once with "1Password authorization was denied; keyhole asks again after <time>"; values already in the secret cache (`timeouts.secret_cache`) are still served. The first lookup after that asks again, and so does the next one after `keyhole status --flush-secrets`. A cancelled request or a service-account error does not count as a denial.

## keyhole.json

A `keyhole.json` in the project root lists the MCP servers. Commit it; it holds references only.

```json
{
  "mcpServers": {
    "github": {
      "command": "github-mcp-server",
      "args": ["stdio"],
      "envFrom": ["op-env:dev-tools"],
      "env": { "GITHUB_TOKEN": "${op://Private/GitHub/token}" }
    },
    "db": {
      "command": "npx",
      "args": ["-y", "some-db-mcp"],
      "env": { "DB_PASSWORD": "${keyring:db-password}" },
      "cwd": "/tmp",
      "shared": true
    },
    "docs": {
      "type": "http",
      "url": "https://mcp.example.com/mcp",
      "headers": { "Authorization": "Bearer ${op://Private/Docs/token}" }
    }
  }
}
```

| Field | Meaning |
| --- | --- |
| `command`, `args` | Stdio server to run. |
| `type` | `stdio` (default when `command` is set) or `http` (when `url` is set). |
| `url`, `headers` | Streamable HTTP server; `headers` values are injected into every request. |
| `env` | Environment of the child. Overrides `envFrom`. |
| `envFrom` | List of `op-env:<environment>` entries; imports a whole 1Password Environment. Applied in order, later entries win. |
| `cwd` | Working directory; relative paths are relative to the project. Default: the project directory. |
| `shared` | Share one backend across all projects whose resolved spec (command, args, env, cwd, url, headers) and executable are identical. The default and relative `cwd` resolve per project, so a shared server needs an absolute `cwd`. Default: one backend per project and server. |

References:

- `${op://Vault/Item/field}`: a 1Password vault item field.
- `${op-env:<environment id or name>/VAR}`: one variable of a 1Password Environment.
- `${keyring:<account>}`: an OS keyring item of service `keyhole`.
- `$${` writes a literal `${`. A bare `${VAR}` is an error: the scheme must say which manager supplies the value.

References are allowed in `env`, `args`, `url` and `headers`. A reference that cannot be resolved marks that server failed with an error naming the reference. Resolved values are never scanned for further references. Put secrets in `env`, not `args`: resolved arguments are part of the process command line, which every local user can read through `/proc/<pid>/cmdline` and `ps` (on Linux unless `/proc` is mounted with `hidepid`), sandbox or not.

Server names match `^[A-Za-z0-9_-]{1,64}$`. Children get a minimal environment (`PATH`, `HOME`, `USER`, `LANG`, `TMPDIR` and the names in `env.inherit`), then `envFrom`, then `env`; the daemon's environment is never passed wholesale.

## Usage

Client commands (all but `secret`) talk to the running daemon over its control socket. Most take `--project <dir>` (default: the current directory). A global `--config <path>` selects the daemon config file.

```
keyhole apply [--harness claude-code|codex] [--in keyhole.json] [--out path] [--force] [-q]
keyhole remove [--out path]
keyhole status [--flush-secrets] [--json]
keyhole prune
keyhole approvals list [--json]
keyhole approvals revoke <server>
keyhole approve <pending-id>
keyhole deny <pending-id>
keyhole secret set <account> [--stdin]
keyhole secret test <ref>
keyhole service install|uninstall|status
```

`apply` validates `keyhole.json`, registers it with the daemon, asks for approval, adds the harness file to `.gitignore` and then writes it (if `.gitignore` cannot be updated, nothing is written). It prints one line per server (`✓ name url`, `✗ name denied`, `✗ name error: ...`). A stdio server whose command the daemon cannot find with its own `PATH`, or whose executable it cannot read, reports `error`, with or without secret references. So does a server with a reference whose provider is not enabled (for example `${op://...}` without `[providers.onepassword] enabled = true`); it is not offered for approval. Exit code: 0 all servers ready, 2 some denied or failed, 1 hard error. Warnings (for example a harness file tracked by git) go to stderr and do not change the exit code. `apply` is idempotent; run it whenever `keyhole.json` changes. It merges into an existing harness file and keeps unrelated entries; an entry with a name that keyhole did not write is refused unless you pass `--force`.

`remove` drops the project's profile and cleans its entries from the harness file first; if the file is gone it warns with the entry names (use `--out` when `apply` used it). `status` shows profiles, running backends, providers and pending approvals; `--flush-secrets` first drops the cached secrets and a remembered 1Password denial. `prune` removes profiles whose project directory is gone or that were unused for `prune_after`; the daemon also prunes at start and hourly.

A profile is identified as `<project basename>-<8 hex of the sha256 of its real path>`, so moving a project creates a new profile. Endpoints live at `http://127.0.0.1:7317/p/<profile>/<server>/mcp` and need `Authorization: Bearer <token>`. URLs and tokens survive daemon restarts, so emitted files stay valid. Backends start on the first request and stop after `backend_idle`; a crashed backend restarts on the next request with backoff.

### Claude Code

```
cd my-project
keyhole apply
claude
```

`apply` writes `.mcp.json` (`{"type": "http", "url": ..., "headers": {"Authorization": ...}}` per server) and gitignores it. Claude Code asks you to trust project MCP servers on first use. The first connection waits for you to answer the approval dialog, so raise Claude Code's MCP server startup timeout to cover it, e.g. `MCP_TIMEOUT=90000 claude` (milliseconds).

### Codex

```
keyhole apply --harness codex
```

This writes `.codex/config.toml` (`[mcp_servers.<name>]` with `url`, `http_headers` and `startup_timeout_sec = 90`) and gitignores it. Codex reads project config only in trusted projects; `apply` prints a reminder. keyhole rewrites the file as TOML, so comments and key order in it are not preserved.

Generated harness files are gitignored (and `apply` warns when git tracks one). They contain only localhost URLs and the endpoint token. Only `keyhole.json` is committed.

### direnv and setup scripts

`apply` can be called from anything that runs in the project. With direnv, a `.envrc` that re-applies when the spec changes:

```
watch_file keyhole.json
keyhole apply -q || true
```

A project setup script simply runs `keyhole apply` (add `--harness codex` for Codex).

## Approval

Every local (stdio) server must be approved before the daemon starts it, whether or not it references secrets; a remote HTTP server needs approval only when it references secrets. A stdio server without references gets the same dialog, which says "no secret references". Expect one dialog per stdio server after each daemon start. The dialog (`osascript` on macOS, `zenity` or `kdialog` on Linux) shows the project directory, server, profile, full command and arguments, working directory, the resolved executable path with its SHA-256, every env var and header with its references by name, `envFrom` entries and the list of secrets. It never shows values. Launchers and interpreters (`npx`, `uvx`, `node`, `python`, `sh`, `docker`, ...) and environment variables that change what runs (`PATH`, `LD_*`, `NODE_OPTIONS`, ...) are flagged because the executable hash cannot pin the code they run.

Approval is keyed by profile, server, spec hash and executable hash, so a changed spec or a changed binary asks again. Approvals are held in daemon memory only: after a restart or new login each server is approved again (at `apply`, or at the first connection for stored profiles). The dialog waits `timeouts.approval`. After `approval.max_denials` denials (default 3) of the same spec, or of the same project and server, further requests are denied without a dialog. `keyhole approvals list` shows what is approved and pending; `keyhole approvals revoke <server>` withdraws an approval and stops that backend.

Without a display (SSH, headless) requests are denied. Set `approval.headless = "cli"` to queue them instead and answer from a terminal: `keyhole approvals list` shows the pending ids, then `keyhole approve <id>` or `keyhole deny <id>`. `keyhole apply` blocks while its request waits, so answer from a second terminal within `timeouts.approval`; an unanswered request is denied. That mode gives no protection against an unsandboxed agent, which can run the same command.

## Troubleshooting

- `keyhole daemon is not running`: start it with `keyhole service install` (or `keyhole daemon` in a terminal). Check `systemctl --user status keyhole` (Linux) or `~/Library/Logs/keyhole.log` (macOS).
- No approval dialog and a "no GUI" error: neither the systemd user environment nor the daemon's own environment has `DISPLAY` or `WAYLAND_DISPLAY`. Run `systemctl --user import-environment DISPLAY WAYLAND_DISPLAY XAUTHORITY` in your desktop session; the next dialog uses it without restarting keyhole. If neither `zenity` nor `kdialog` is found, install one from your distribution's packages: keyhole only uses them from root-owned system directories (`/usr/bin`, `/bin`, `/usr/local/bin`, `/run/current-system/sw/bin`), never from `PATH`, and the error names the directories it searched. A copy in your home directory is ignored. On a headless machine use `approval.headless = "cli"`.
- Harness reports a connection timeout on first use: the approval dialog was still open. Answer it faster or raise Claude Code's MCP server startup timeout (e.g. `MCP_TIMEOUT=90000 claude`, milliseconds); for Codex raise `startup_timeout_sec`.
- Port in use: another process holds `listen`. Change `listen` in the config and run `keyhole apply` again so the emitted URLs change.
- A server is `denied` after repeated denials: run `keyhole approvals revoke <server>` in the project to reset its denial counters, then `keyhole apply` to ask again.
- A backend fails to start: the daemon logs (JSON on stderr, so the journal or `~/Library/Logs/keyhole.log`) carry a `backend start failed` warning with the `server`, `profile` and error (repeats of the same error are dropped for 30 s), and each line the backend writes to stderr as an `info` record with its `server` name. A backend that prints its own secrets to stderr puts them in that log; set `log_level = "warn"` to drop those lines.
- `apply` reports `error: server "x": command "y" not found`, or a backend is not found after a `PATH` change: the daemon resolves commands with the `PATH` captured at `keyhole service install`, not your shell's. Run `keyhole service install` again, or use an absolute `command`.
- 1Password prompts or errors: unlock the desktop app and check `account`; test with `keyhole secret test`. After the app restarts or relocks, the next connection retries on its own. After you denied the prompt by mistake, run `keyhole status --flush-secrets` to be asked again at once.

## Development

See [AGENTS.md](AGENTS.md), [documentation/architecture.md](documentation/architecture.md) and the decision records in [documentation/adr/](documentation/adr/README.md). Dependencies are vendored; run `make vendor` after changing `go.mod`. Building and testing keyhole needs only Go (and a C compiler for CGO); Node is used only by the release workflow, pinned in `release/` (see AGENTS.md).
