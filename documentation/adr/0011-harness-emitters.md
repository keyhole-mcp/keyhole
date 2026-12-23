# 0011. Harness emitters

Status: Accepted, amended by 0029

## Context

After `keyhole apply` the agent harness (Claude Code, Codex) must learn the project's endpoint URLs and bearer token. Those live in project config files that users also edit by hand and that may be committed. The token is an endpoint credential; password-manager secrets never reach these files.

## Decision

- One client with pluggable emitters (`claude-code` writes `.mcp.json`, `codex` writes `.codex/config.toml`), each merging into the existing file instead of replacing it.
- Generated files are gitignored: the client appends `/<path>` to the project `.gitignore` and reports an error when the file is already tracked by git, with the `git rm --cached` command to run.
- Foreign-entry protection: an entry name that exists in the file but is not in the profile's managed list is never overwritten without `--force`. Names previously managed and no longer applied are removed. Unparseable files are never overwritten.
- Writes are atomic (temp file, rename), mode 0600; the Codex file round-trips through a generic map, so its comments and key order are not preserved.

## Consequences

A user's own MCP entries survive every apply. A name clash needs an explicit choice. Codex files lose comments on first emit. Adding a harness means one new emitter package.
