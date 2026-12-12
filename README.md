# keyhole

keyhole is a user daemon plus a client CLI (one binary) that keeps secrets out of MCP server configuration files.

A project commits a `keyhole.json` that holds only references such as `${op://vault/item/field}`. The daemon resolves them from a password manager (1Password, OS keyring) after the user approves the spec through a native prompt, runs or proxies the MCP servers, and exposes each project profile as local Streamable HTTP endpoints. The client writes a harness-ready config (Claude Code, Codex) that contains localhost URLs and an endpoint token, and no secrets.

Supported platforms: Linux and macOS (amd64, arm64).

## Build

Requires Go (see `go.mod`).

```
make build
./bin/keyhole --version
```

## Usage

All client commands except `secret` talk to the running daemon over its control socket; most take `--project <dir>` (default: current directory). A global `--config <path>` selects the daemon config file.

```
keyhole daemon                                  # run the daemon in the foreground
keyhole apply [--harness claude-code|codex] [--in keyhole.json] [--out path] [--force] [-q]
keyhole remove [--out path]                    # drop the project profile and its harness entries
keyhole status [--flush-secrets] [--json]
keyhole prune                                   # remove stale profiles
keyhole approvals list [--json]
keyhole approvals revoke <server>
keyhole approve <pending-id>                    # headless approval mode
keyhole deny <pending-id>
keyhole secret set <account> [--stdin]          # store a value in the OS keyring
keyhole secret test <ref>                       # resolve locally; prints only the size
```

`apply` validates `keyhole.json`, registers it with the daemon, writes the harness file (`.mcp.json` for Claude Code, `.codex/config.toml` for Codex; both contain an endpoint token) and adds it to `.gitignore`. It prints one line per server (`✓ name url`, `✗ name denied`, `✗ name error: ...`). Exit code: 0 all servers ready, 2 some denied or failed, 1 hard error. Warnings (for example a harness file tracked by git) go to stderr and do not change the exit code.

`remove` cleans the harness file first, then the profile; if the file is gone it warns with the entry names (use `--out` when `apply` used it).

`secret set` reads the value without echo from a terminal; without a terminal it requires `--stdin`. `secret test` accepts `${keyring:name}`, `${op://Vault/Item/field}`, `${op-env:Env/VAR}` (braces optional); `op-env:Env` resolves a whole environment and prints the variable count.

## Development

See [AGENTS.md](AGENTS.md) and [documentation/architecture.md](documentation/architecture.md).
