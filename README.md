# keyhole

keyhole is a user daemon plus a client CLI (one binary) that keeps secrets out of MCP server configuration files.

A project commits a `keyhole.json` that holds only references such as `${op://vault/item/field}`. The daemon resolves them from a password manager (1Password, OS keyring) after the user approves the spec through a native prompt, runs or proxies the MCP servers, and exposes each project profile as local Streamable HTTP endpoints. The client writes a harness-ready config (Claude Code, Codex) that contains localhost URLs and an endpoint token, and no secrets.

Supported platforms: Linux and macOS (amd64, arm64).

## Install

_Filled in by later tasks._

## Usage

```
keyhole --version
```

_Command documentation is filled in as commands are added._

## Development

See [AGENTS.md](AGENTS.md) and [documentation/architecture.md](documentation/architecture.md).
