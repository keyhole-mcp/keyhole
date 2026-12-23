# keyhole

[![CI](https://github.com/keyhole-mcp/keyhole/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/keyhole-mcp/keyhole/actions/workflows/ci.yml?query=branch%3Amain)
[![OpenSSF Scorecard](https://api.scorecard.dev/projects/github.com/keyhole-mcp/keyhole/badge)](https://scorecard.dev/viewer/?uri=github.com/keyhole-mcp/keyhole)
[![License: Apache-2.0](https://img.shields.io/badge/license-Apache--2.0-blue)](LICENSE)

Agent harnesses such as Claude Code, Codex and Cursor start MCP servers themselves and want their secrets as plain environment variables or values in config files. Those files leak through git and backups, and the agent itself (an LLM with shell access, possibly prompt-injected) can read them and send them elsewhere.

keyhole is a user daemon plus a client CLI in one binary. A project commits a `keyhole.json` that holds only references such as `${op://Private/GitHub/token}`. The daemon resolves them from a password manager (1Password, the OS keyring) after you approve the server in a native dialog. It runs or proxies the MCP servers and serves each project as local Streamable HTTP endpoints. The client writes the harness config (`.mcp.json` for Claude Code, `.codex/config.toml` for Codex, `.cursor/mcp.json` for Cursor). That file contains only `127.0.0.1` URLs and an endpoint token, is ignored by git, and never contains a secret.

Supported platforms: Linux and macOS (amd64, arm64).

## Quick start

A project with two authenticated servers: GitHub's MCP server run locally with a token from 1Password, and a remote server that takes a bearer token from the OS keyring. Each step links to its full section.

1. **Install keyhole and the servers' commands** ([Install](#install)). Desktop auth for 1Password needs a CGO build: have a C compiler installed, or use a release tarball. Install `github-mcp-server` too, in a directory on your `PATH`.

   ```
   go install github.com/keyhole-mcp/keyhole/cmd/keyhole@latest
   ```

2. **Enable 1Password** in the daemon config, `~/.config/keyhole/config.toml` on Linux or `~/Library/Application Support/keyhole/config.toml` on macOS ([Configure providers](#configure-providers)). The OS keyring is enabled by default.

   ```toml
   [providers.onepassword]
   enabled = true
   auth = "desktop"
   account = "my-account-name"
   ```

3. **Start the daemon at login** ([Run the daemon at login](#run-the-daemon-at-login)). The daemon reads its config only when it starts, and finds commands with the `PATH` your shell has now. After changing either, run `keyhole service install` again: it stores the new `PATH` and restarts the daemon.

   ```
   keyhole service install
   ```

   On Linux, if `install` prints a `systemctl --user import-environment ...` line, run it, or the approval dialog cannot appear.

4. **Store and check your secrets.** `secret test` prints only the value's size.

   ```
   keyhole secret set docs-token
   keyhole secret test '${keyring:docs-token}'
   keyhole secret test '${op://Engineering/GitHub/token}'
   ```

5. **Write `keyhole.json`** in the project root and commit it ([keyhole.json](#keyholejson)). It holds references only.

   ```json
   {
     "mcpServers": {
       "github": {
         "command": "github-mcp-server",
         "args": ["stdio"],
         "env": { "GITHUB_TOKEN": "${op://Engineering/GitHub/token}" }
       },
       "docs": {
         "type": "http",
         "url": "https://mcp.example.com/mcp",
         "headers": { "Authorization": "Bearer ${keyring:docs-token}" }
       }
     }
   }
   ```

6. **Apply it and start the harness** ([Usage](#usage)):

   ```
   keyhole apply                   # finds your harnesses; to choose: --harness codex
   MCP_TIMEOUT=90000 claude
   ```

   `apply` shows one approval dialog per server: `github` because it runs locally, `docs` because it uses a secret ([Approval](#approval)). It then writes the harness files (`.mcp.json` for Claude Code, `.codex/config.toml` for Codex, `.cursor/mcp.json` for Cursor; [which harness](#which-harness)), gitignored, with local URLs and an endpoint token. Secrets are resolved only when the harness first connects, so that is when 1Password asks you to authorize the daemon. This is a second prompt, separate from the one `secret test` caused in step 4, and on Linux it names "Unknown Application" for the installed service; allow it ([the authorization prompt](#1password)). `MCP_TIMEOUT` gives Claude Code time to wait for that prompt or an approval dialog. Claude Code also asks you to trust the project's MCP servers on first use.

Run `keyhole apply` again whenever `keyhole.json` changes. Approvals live only in the daemon's memory, so the dialogs come back after the daemon restarts or you log in again.

**Or let the agent write `keyhole.json`.** In a project without one, run `keyhole apply` anyway: it writes the harness file with only the [built-in `keyhole` server](#built-in-keyhole-server). Then ask the agent to set up keyhole for the servers you want. It writes references only, checks the file with the built-in server, and asks you to store secrets, run `keyhole apply` and approve.

## What keyhole guarantees

**Always, even if the agent is not sandboxed:**

- keyhole never writes a secret to disk: not in `keyhole.json`, the generated harness file or its own state. (A server that prints a secret to stderr is the exception; see Known limits.)
- A secret is resolved only for a server you approved in a native dialog. Every local server needs approval, and any change to its spec or binary asks again.
- With 1Password desktop auth, no other program can read your vault without its own 1Password authorization prompt.

**Only if the agent runs in a sandbox:**

- The agent cannot read running servers' environments (`/proc/<pid>/environ`, `ps`).
- The agent cannot read keyring items (`secret-tool`, `security`), including a 1Password service-account token stored there.
- The agent cannot tamper with keyhole's binary, service or state.

Without a sandbox, a determined process running as your user can get at secrets by other means; the approval dialog then only stops opportunistic grabs. If your agent is not sandboxed, use 1Password with desktop auth.

### What a sandbox must block

The agent only needs the endpoint URL and token from the harness file, so it keeps working with all of this blocked. Deny the agent (default paths shown):

| Block | Linux | macOS |
| --- | --- | --- |
| keyhole's socket, config and state | `$XDG_RUNTIME_DIR/keyhole/`, `~/.config/keyhole/`, `~/.local/state/keyhole/` | `~/Library/Application Support/keyhole/` |
| the user service manager and session bus | `$XDG_RUNTIME_DIR/systemd/`, `$XDG_RUNTIME_DIR/bus` | launchd job management, not just the `launchctl` binary |
| the keyring | the session bus (above) | the login keychain |
| writes to service configuration | `~/.config/environment.d/` and every writable path in `systemd-analyze --user unit-paths` (e.g. `~/.config/systemd/`, `~/.local/share/systemd/`) | `~/Library/LaunchAgents/` |
| writes to the keyhole binary and your own `PATH` directories | e.g. `~/.local/bin`, `~/go/bin` | e.g. `/opt/homebrew/bin` |
| inspecting other processes | own PID namespace and `/proc`, `perf_event_open` blocked (a default Docker or Podman container; bwrap with `--unshare-pid --proc /proc` and a seccomp filter) | no access to other processes (e.g. a VM-based container) |

Why each matters is in [architecture.md](documentation/architecture.md#threat-model).

### Known limits

- **Server stderr is logged.** If a server prints a secret to stderr, it lands in the daemon log. Set `log_level = "warn"` to drop server output.
- **Memory.** The daemon blocks core dumps and debugger attach (on Linux it is non-dumpable; on macOS it denies ptrace), but not root, swap (use encrypted swap) or, on macOS, tools with `task_for_pid` access.
- **`approval.headless = "cli"`** lets any process of your user approve requests; use it only on a headless machine.
- **Keyring items are readable by any process of your user** while the keyring is unlocked, on both platforms. The Secret Service API has no per-app access control, and on macOS keyhole stores Keychain items through `/usr/bin/security`, so the Keychain's per-app access list trusts that tool, not keyhole, and any process can read them with `security find-generic-password` without a prompt. This covers `${keyring:…}` values and a 1Password service-account token. For anything sensitive use 1Password with desktop auth, or a sandbox that blocks the keyring.

Details: [documentation/architecture.md](documentation/architecture.md#threat-model).

## Install

Each [release](https://github.com/keyhole-mcp/keyhole/releases/latest) has `.deb` and `.rpm` packages for Linux and tarballs for Linux and macOS, for amd64 and arm64, each with a `.sha256` file. They are built natively with CGO enabled, so the 1Password desktop-app integration works without anything extra. Asset names follow `keyhole_<version>_<os>_<arch>.<ext>`, with the version without its leading `v`; packages exist from the first release after v1.3.0.

Debian and Ubuntu:

```
ARCH=amd64   # or arm64
VERSION=$(curl -fsSL https://api.github.com/repos/keyhole-mcp/keyhole/releases/latest | sed -n 's/^ *"tag_name": *"v\([^"]*\)".*/\1/p')
curl -fLO "https://github.com/keyhole-mcp/keyhole/releases/download/v$VERSION/keyhole_${VERSION}_linux_$ARCH.deb"
curl -fLO "https://github.com/keyhole-mcp/keyhole/releases/download/v$VERSION/keyhole_${VERSION}_linux_$ARCH.deb.sha256"
sha256sum -c "keyhole_${VERSION}_linux_$ARCH.deb.sha256"
sudo apt install "./keyhole_${VERSION}_linux_$ARCH.deb"
```

Fedora and other RPM distributions:

```
ARCH=amd64   # or arm64
VERSION=$(curl -fsSL https://api.github.com/repos/keyhole-mcp/keyhole/releases/latest | sed -n 's/^ *"tag_name": *"v\([^"]*\)".*/\1/p')
curl -fLO "https://github.com/keyhole-mcp/keyhole/releases/download/v$VERSION/keyhole_${VERSION}_linux_$ARCH.rpm"
curl -fLO "https://github.com/keyhole-mcp/keyhole/releases/download/v$VERSION/keyhole_${VERSION}_linux_$ARCH.rpm.sha256"
sha256sum -c "keyhole_${VERSION}_linux_$ARCH.rpm.sha256"
sudo dnf install "./keyhole_${VERSION}_linux_$ARCH.rpm"
```

The packages install `/usr/bin/keyhole`, and the README, `LICENSE` and `THIRD_PARTY_LICENSES` under `/usr/share/doc/keyhole/`, and need the glibc version the release was built against (the package manager says which if yours is older; the tarball binary has the same need). They do not set up or restart the service (see [Run the daemon at login](#run-the-daemon-at-login)): after upgrading the package, restart a running service with `systemctl --user restart keyhole.service`, and run `keyhole service uninstall` before removing the package.

macOS, or Linux without a package manager: download `keyhole_<version>_<os>_<arch>.tar.gz` and its `.sha256` file the same way, check it with `shasum -a 256 -c` (macOS) or `sha256sum -c`, and copy the `keyhole` binary from the archive to a directory on your `PATH`.

Each tarball and package of releases after v1.4.0 also has a signed build provenance attestation, which shows it was built from this repository by its release workflow. To check one, with the [GitHub CLI](https://cli.github.com/):

```
gh attestation verify "keyhole_${VERSION}_linux_$ARCH.deb" --repo keyhole-mcp/keyhole --signer-workflow keyhole-mcp/keyhole/.github/workflows/release.yml
```

With Go:

```
go install github.com/keyhole-mcp/keyhole/cmd/keyhole@latest
```

Releases up to v1.2.0 used the module path `github.com/mahe-fi/keyhole`; later releases install only from the path above. `go install github.com/mahe-fi/keyhole/cmd/keyhole@v1.2.0` still installs v1.2.0.

`go install` needs `CGO_ENABLED=1` and a C compiler for the 1Password desktop-app integration; without CGO that auth mode is unavailable. To build from a checkout:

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
- macOS: writes `~/Library/LaunchAgents/io.github.keyhole-mcp.keyhole.plist` and loads it with `launchctl`. Daemon output goes to `~/Library/Logs/keyhole.log`.
- Reinstalling restarts the service so a new binary, `PATH` or config takes effect.
- The absolute entries of the `PATH` of the shell that runs `install` (empty and relative entries are dropped) are stored in the service, because service managers start with a minimal `PATH` and stdio backends such as `npx` or `uvx` would not be found. Reinstall after changing your `PATH`. `install` refuses an executable path or `PATH` containing control characters.
- On Linux the approval dialog needs `DISPLAY` or `WAYLAND_DISPLAY` in the systemd user environment. keyhole reads that environment (`systemctl --user show-environment`) at each dialog, so it works even when the service starts before the desktop session. Most desktops export these variables at login. If they are missing, `install` prints `systemctl --user import-environment DISPLAY WAYLAND_DISPLAY XAUTHORITY`; run it (or add it to your session startup). keyhole does not need a restart afterwards.

`keyhole daemon` runs the daemon in the foreground instead.

## Configure providers

The daemon reads `$XDG_CONFIG_HOME/keyhole/config.toml` (default `~/.config/keyhole/config.toml`) on Linux and `~/Library/Application Support/keyhole/config.toml` on macOS; `--config <path>` selects another file. A missing file means the defaults. The file never contains secrets, and unknown keys are an error.

The daemon reads the file only when it starts, so restart it after a change: run `keyhole service install` again for the installed service, or stop and rerun `keyhole daemon`. `keyhole secret test` reads the file itself each time it runs, so it can succeed while the running daemon still has the old settings.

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
approval = "60s"                # how long an approval dialog, or a 1Password lookup, waits
secret_cache = "5m"             # resolved secrets are cached in memory this long
backend_idle = "10m"            # idle backends are stopped
elicitation = "10m"             # parked elicitation requests expire

[approval]
headless = "deny"               # "deny" or "cli"
max_denials = 3                 # auto-deny after this many denials

[notifications]
desktop = true                  # desktop notifications for security events; false: log and keyhole status only
```

### OS keyring

Enabled by default (Secret Service on Linux, Keychain on macOS; service name `keyhole`).

Any other program running as your user can read these items without a prompt, on macOS too; see [Known limits](#known-limits).

```
keyhole secret set github-token          # reads the value without echo
printf %s "$TOKEN" | keyhole secret set github-token --stdin
keyhole secret test '${keyring:github-token}'   # prints only the size
```

Reference it as `${keyring:github-token}`.

### 1Password

Not enabled by default. Pick one way to authenticate.

**Desktop app** (recommended): needs the 1Password desktop app, unlocked, with SDK integration turned on.

```toml
[providers.onepassword]
enabled = true
auth = "desktop"
account = "my-account-name"
```

**Service account:** store the token in the keyring, then point the config at it. Any program running as your user can read the token there and use the service account's vaults without a prompt (see [Known limits](#known-limits)), which is why desktop auth is recommended.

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

**The authorization prompt.** With desktop auth, 1Password asks you to authorize the keyhole daemon. On Linux the prompt does not say "keyhole", because the hardened daemon hides its executable:

| keyhole runs as | 1Password shows |
| --- | --- |
| the installed service | "Unknown Application" |
| `keyhole daemon` in a terminal | the terminal app, e.g. Konsole |
| `keyhole secret test` | keyhole |

To recognise it: the prompt appears right after keyhole's own approval dialog or a request to a server with an `op://` or `op-env:` reference, and the daemon log shows `asking 1Password to authorize keyhole` at the same moment (not with `log_level = "warn"`). The line also appears when a lookup follows more than about 10 idle minutes, because 1Password then asks again.

**How often it asks.** The authorization lasts until 10 minutes of inactivity, until 1Password locks, or until the daemon restarts. Resolved values are cached for `timeouts.secret_cache` (default `5m`).

**When it fails:**

- 1Password not running, locked or restarted: only servers with 1Password references fail, naming the reference. The next connection retries; no daemon restart needed. After a lock, 1Password shows its unlock prompt and then asks to authorize keyhole again.
- You leave 1Password's prompt unanswered: the request fails after `timeouts.approval` (default `60s`) with "1Password did not answer within <time>". Until you answer the prompt, or the daemon restarts, every other 1Password lookup fails at once with "1Password is waiting for an answer to an earlier prompt; approve it in 1Password", so a second prompt never stacks up. A late answer still counts: approving authorizes keyhole, and denying starts the 60-second pause below.
- You deny 1Password's prompt: keyhole stops asking for 60 seconds. Meanwhile every 1Password lookup, in every project, fails with "1Password authorization was denied; keyhole asks again after <time>"; cached values still work. Run `keyhole status --flush-secrets` to be asked again at once.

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
| `envFrom` | List of `op-env:<environment>` entries; imports a whole 1Password Environment. Applied in order, later entries win. Other schemes are rejected: `keyring` and `op` hold single values, so use them in `env`. |
| `cwd` | Working directory; relative paths are relative to the project. Default: the project directory. |
| `shared` | Share one backend across all projects whose resolved spec (command, args, env, cwd, url, headers) and executable are identical. The default and relative `cwd` resolve per project, so a shared server needs an absolute `cwd`. Default: one backend per project and server. |

References:

- `${op://Vault/Item/field}`: a 1Password vault item field.
- `${op-env:<environment id or name>/VAR}`: one variable of a 1Password Environment.
- `${keyring:<account>}`: an OS keyring item of service `keyhole`.
- `$${` writes a literal `${`. A bare `${VAR}` is an error: the scheme must say which manager supplies the value.

References are allowed in `env`, `args`, `url` and `headers`. A reference that cannot be resolved marks that server failed with an error naming the reference. Resolved values are never scanned for further references. Put secrets in `env`, not `args`: resolved arguments are part of the process command line, which every local user can read through `/proc/<pid>/cmdline` and `ps` (on Linux unless `/proc` is mounted with `hidepid`), sandbox or not.

Server names match `^[A-Za-z0-9_-]{1,64}$`; `keyhole` is reserved for the [built-in server](#built-in-keyhole-server). Children get a minimal environment (`PATH`, `HOME`, `USER`, `LANG`, `TMPDIR` and the names in `env.inherit`), then `envFrom`, then `env`; the daemon's environment is never passed wholesale.

### Sharing keyhole.json with a team

Everyone who clones the project resolves the same references against their own password manager, so a reference works only for someone who has a secret under exactly that name:

- `${op://Vault/Item/field}`: a vault shared with the team (for example `Engineering`) gives everyone the same path. A personal vault holds a different item for each person, and its name can differ between account types, so agree on the vault and item names when you reference one.
- `${op-env:...}`: everyone needs access to the same 1Password Environment.
- `${keyring:<account>}`: each person runs `keyhole secret set <account>` once, with the account name the file uses. List those names in the project's own setup notes.

`apply` does not resolve references: it reports an error only for a reference whose provider is not enabled, and still reports `✓` for a server whose secret is missing. The server fails when the harness first connects, with an error naming the reference; the other servers still work. Check each reference beforehand with `keyhole secret test '<ref>'`.

## Usage

```
keyhole apply [--harness auto|claude-code|codex|cursor]... [--in keyhole.json] [--out path] [--force] [-q]
keyhole remove [--out path]
keyhole status [--flush-secrets] [--json] [--ack]
keyhole prune
keyhole approvals list [--json]
keyhole approvals revoke <server>
keyhole approve <pending-id>
keyhole deny <pending-id>
keyhole secret set <account> [--stdin]
keyhole secret test <ref>
keyhole service install|uninstall|status
```

All commands except `secret` and `service` talk to the running daemon. Most take `--project <dir>` (default: current directory); `--config <path>` selects the daemon config.

| Command | What it does |
| --- | --- |
| `apply` | Validates `keyhole.json`, registers it, asks for approval, makes git ignore the harness files and writes them, with the built-in `keyhole` server next to yours. Without `keyhole.json` the project has only the built-in server, and `apply` says so on stderr, even with `-q`, because any servers applied before are removed (an `--in` file that does not exist is an error). Run it whenever `keyhole.json` changes; it is idempotent. |
| `remove` | Drops the project's profile and removes its entries from the files of all its harnesses (pass the same `--out` as `apply`). |
| `status` | Shows security events first, then profiles, running servers, providers and pending approvals. `--ack` clears the events it shows. `--flush-secrets` clears cached secrets and a remembered 1Password denial. |
| `prune` | Removes profiles (not files) whose project directory is gone or that were unused for `prune_after`. The daemon also prunes at start and hourly. |

**`apply` output.** One line per server: `✓ name url`, `✗ name denied` or `✗ name error: ...`. A server fails with `error` when the daemon cannot find or read its command, or when it uses a reference whose provider is not enabled. Exit code: `0` all ready, `2` some denied or failed, `1` hard error. Warnings go to stderr, even with `-q`, and do not change the exit code; read them, since one says git tracks the harness file and its endpoint token.

**Harness files.** `apply` merges into an existing file and keeps unrelated entries. It refuses to overwrite an entry it did not write unless you pass `--force`. That includes a hand-written entry named `keyhole`, the name of the built-in server: remove it, or pass `--force` to replace it. `--harness` picks the formats and `--out` the path ([which harness](#which-harness)). Before writing, `apply` makes git ignore the file:

- inside the project: an entry in the project's `.gitignore`;
- outside the project, in another git repository: an entry in that repository's `.git/info/exclude`, which is local to that clone and never committed;
- outside any git repository: nothing to ignore it in, so `apply` warns.

If the project's `.gitignore` cannot be updated, `apply` writes nothing. Outside the project, any problem (git refuses the repository, a `!` rule in its `.gitignore` overrides the exclude) is a warning. `apply` also warns when git tracks the harness file.

**Profiles and endpoints.** Each project directory gets a profile, `<project>-<hash>`. Each server is served at `http://127.0.0.1:7317/p/<profile>/<server>/mcp` (`127.0.0.1:7317` is the default `listen`) with a bearer token. URLs and tokens survive daemon restarts; moving the project directory creates a new endpoint. Servers start on the first request, stop after `backend_idle` and restart with backoff after a crash.

### Which harness

By default (`--harness auto`) `apply` writes the file of every harness that applies to the project, and says on stderr which ones and why (not with `-q`):

- those applied to the project before;
- those it finds in the project directory: `.claude/` or `.mcp.json` for Claude Code, `.codex/` for Codex, `.cursor/` for Cursor;
- Claude Code, if there is none of either.

To choose, name one or more: `--harness cursor`, `--harness claude-code,codex`, or repeat the flag. That writes only those files; harnesses applied before stay registered, and the next `auto` updates them too. To drop one, run `keyhole remove` and apply again with `--harness`. `auto` would pick up a harness whose directory (or `.mcp.json`, which `remove` cleans but does not delete) is still there, so keep naming the ones you want.

All harnesses of a project share its endpoints, token, approvals and running servers. `apply` writes all the files or none: when one cannot be written (an entry it did not write, a file it cannot parse), the others stay as they were; name the others with `--harness` to go on without it. `--force` applies to every file written. `--out` needs a single harness; the path does not influence which one `auto` chooses.

Generated harness files are ignored by git (and `apply` warns when git tracks one). They contain only localhost URLs and the endpoint token. Only `keyhole.json` is committed.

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

### Cursor

```
keyhole apply --harness cursor
```

This writes `.cursor/mcp.json` (`{"url": ..., "headers": {"Authorization": ...}}` per server under `mcpServers`) and gitignores it. Cursor may ask you to approve the project's servers; in the Cursor CLI, `agent mcp enable <name>` approves one. The file must be plain JSON: `apply` refuses to change one with comments. Key order in it is not preserved.

### Built-in keyhole server

Every project also gets a server named `keyhole`, served by the daemon itself. Its instructions, which agents such as Claude Code read before loading any tool, say that keyhole manages the project's MCP servers: to change them, the agent calls `bootstrap` and edits `keyhole.json`, and never adds servers to `.mcp.json`, `.codex/config.toml` or `.cursor/mcp.json` or runs `claude mcp add` or `codex mcp add`, which would bypass keyhole's approval and secret handling, and that it calls `status` when a server fails or is missing. It gives the agent three read-only tools:

- `bootstrap`: how to write `keyhole.json` (format, reference syntax, which providers this daemon has enabled, examples), the servers the project already has, and the workflow.
- `status`: for when a call to one of the project's servers fails or a server is missing. For each server it gives the state and the next step: `ready`, `needs approval` (the next call asks for approval; when the last attempt found no GUI or timed out, it says so and what to do), `waiting for approval` (with the `keyhole approve <id>` to run when the request waits in the CLI queue), `denied` (N of `max_denials`; the agent should ask you before calling again), `auto-denied` (you run `keyhole approvals revoke <server>`), `provider missing`, `failing` (the sanitized error, when, and any backoff before the next try) or `name conflict`. It also shows the daemon version, the enabled providers, `approval.headless`, and when `keyhole.json` was last applied; it does not read the file, so later edits show only after `keyhole apply`.
- `validate`: checks a `keyhole.json` the agent wrote before you run `keyhole apply`. It reports what `apply` would reject, references whose provider is not enabled, commands not on the daemon's `PATH`, and which servers `apply` would add, change or remove and show an approval dialog for.

It starts no process and resolves no secret, so it needs no approval. It never checks whether a secret exists, changes nothing, and sees only this project: its server names and the reference strings in its `keyhole.json`, never a value. `validate` does tell the agent whether a command is on the daemon's `PATH` and whether an executable exists at an absolute path it names, which a sandbox might otherwise hide.

### direnv and setup scripts

`apply` can be called from anything that runs in the project. With direnv, a `.envrc` that re-applies when the spec changes:

```
watch_file keyhole.json
keyhole apply -q || true
```

A project setup script simply runs `keyhole apply`. It writes the files of all [harnesses it finds](#which-harness); add `--harness <name>` to choose.

## Approval

**What needs approval:** every local (stdio) server, whether or not it uses secrets, and every remote server that uses secrets. Expect one dialog per such server after each daemon start.

**The dialog asks** `Allow "<server>" to start?` (or `... with secrets?`) in large bold text, with **Allow** and **Deny** buttons; Deny is the default on zenity and macOS. Under the question it lists the project, profile, full command and arguments, working directory, executable path and SHA-256, and every secret reference by name, with any warnings (at the top on macOS). It never shows values. On Linux keyhole uses `zenity`, or `kdialog` on KDE when it is installed. It flags launchers and interpreters (`npx`, `uvx`, `node`, `python`, `sh`, `docker`, ...) and variables such as `PATH`, `LD_*` or `NODE_OPTIONS`, because the executable hash cannot pin the code they run.

**When it asks again:**

- the server's spec or its binary changed;
- the daemon restarted or you logged in again (approvals live only in memory); the dialog then appears at the next `apply` or the harness's first connection.

**Limits.** The dialog waits `timeouts.approval`. After `approval.max_denials` denials (default 3) of the same server, further requests are denied without a dialog.

**Managing approvals:** `keyhole approvals list` shows approved and pending servers; `keyhole approvals revoke <server>` withdraws an approval and stops the server.

**Without a display** (SSH, headless) requests are denied. To approve from a terminal instead, set `approval.headless = "cli"`:

1. Run `keyhole apply`, or connect the harness; the request waits.
2. In a second terminal, `keyhole approvals list` shows the pending id.
3. `keyhole approve <id>` or `keyhole deny <id>` within `timeouts.approval`; an unanswered request fails with `approval timed out`.

This mode gives no protection against an unsandboxed agent, which can run the same commands.

## Security events

The daemon shows a desktop notification when something looks like an attack on keyhole or is refused for your safety:

| Notification | What happened |
| --- | --- |
| Blocked another user | A process of another user tried the control socket. |
| Blocked root | A root process tried the control socket, most often keyhole run with `sudo`. Run it without. |
| Blocked unknown connection | keyhole could not tell who connected to the control socket. |
| Blocked a web page | A request with a foreign Host or Origin reached a local endpoint: a web page may be trying to reach keyhole. |
| Wrong token for &lt;server&gt; | A local program used a wrong endpoint token. After `remove` and `apply`, restart your agent so it reads the new config. |
| Blocked redirect from &lt;server&gt; | A remote server redirected to another site; keyhole did not follow, so its headers were not sent. If the server moved, update its URL. |
| &lt;server&gt; still trying to start | You denied the server `max_denials` times and something still starts it, usually your agent reconnecting. Remove it from `keyhole.json` if you don't want it. |

Each kind is shown at most once every 10 minutes for the same project and server, or for the same user (the last one once until the daemon restarts). `keyhole status` lists them all, with counts, until you run `keyhole status --ack`; the list is kept in memory only. Without a desktop session, or with `[notifications] desktop = false`, they appear only there and in the daemon log. On Linux the daemon uses the freedesktop notification service on its session bus; on macOS, `osascript`, so the notifications come from Script Editor, which you may have to allow once.

## Troubleshooting

- `keyhole daemon is not running`: start it with `keyhole service install` (or `keyhole daemon` in a terminal). Check `systemctl --user status keyhole` (Linux) or `~/Library/Logs/keyhole.log` (macOS).
- No approval dialog and a "no GUI" error: neither the systemd user environment nor the daemon's own environment has `DISPLAY` or `WAYLAND_DISPLAY`. Run `systemctl --user import-environment DISPLAY WAYLAND_DISPLAY XAUTHORITY` in your desktop session; the next dialog uses it without restarting keyhole. If neither `zenity` nor `kdialog` is found, install one from your distribution's packages: keyhole only uses them from root-owned system directories (`/usr/bin`, `/bin`, `/usr/local/bin`, `/run/current-system/sw/bin`), never from `PATH`, and the error names the directories it searched. A copy in your home directory is ignored. On a headless machine use `approval.headless = "cli"`.
- Harness reports a connection timeout on first use: the approval dialog was still open. Answer it faster or raise Claude Code's MCP server startup timeout (e.g. `MCP_TIMEOUT=90000 claude`, milliseconds); for Codex raise `startup_timeout_sec`.
- Port in use: another process holds `listen`. Change `listen` in the config, restart the daemon (`keyhole service install`, or rerun `keyhole daemon`), then run `keyhole apply` again so the emitted URLs change.
- A server is `denied` after repeated denials: run `keyhole approvals revoke <server>` in the project to reset its denial counters, then `keyhole apply` to ask again.
- A backend fails to start: the daemon logs (JSON on stderr, so the journal or `~/Library/Logs/keyhole.log`) carry a `backend start failed` warning with the `server`, `profile` and error (repeats of the same error are dropped for 30 s), and each line the backend writes to stderr as an `info` record with its `server` name. A backend that prints its own secrets to stderr puts them in that log; set `log_level = "warn"` to drop those lines.
- `apply` reports `error: server "x": command "y" not found`, or a backend is not found after a `PATH` change: the installed service resolves commands with the `PATH` captured at `keyhole service install`, and a daemon started with `keyhole daemon` with the `PATH` it was started with; either can differ from your shell's. From a shell whose `PATH` has the command, run `keyhole service install` again or restart `keyhole daemon`, or use an absolute `command`.
- 1Password prompts or errors: unlock the desktop app and check `account`; test with `keyhole secret test`. After the app restarts or relocks, the next connection retries on its own. After you denied the prompt by mistake, run `keyhole status --flush-secrets` to be asked again at once.

## Security

Report vulnerabilities privately, as [SECURITY.md](SECURITY.md) describes, not in public issues.

## License

keyhole is licensed under the [Apache License 2.0](LICENSE). Release tarballs and packages include the licenses of the third-party code built into the binary in `THIRD_PARTY_LICENSES`.

## Development

To contribute, see [CONTRIBUTING.md](CONTRIBUTING.md). The full development rules are in [AGENTS.md](AGENTS.md); see also [documentation/architecture.md](documentation/architecture.md) and the decision records in [documentation/adr/](documentation/adr/README.md). Dependencies are vendored; run `make vendor` after changing `go.mod`. Building and testing keyhole needs only Go (and a C compiler for CGO); Node is used only by the release workflow, pinned in `release/` (see AGENTS.md).
