# Setting up keyhole in this project

keyhole runs this project's MCP servers for the agent. The servers are listed in `keyhole.json` in the project root. The file holds **references** to secrets, never secret values. The user approves each server in a dialog, and keyhole resolves the references from their password manager. You write references only; you never see, ask for or handle a secret value.

## Workflow

1. Write or extend `keyhole.json` with references only (format below).
2. Call this server's `validate` tool with the file's full text, and fix what it reports.
3. Ask the user to store any secret the file references that they have not stored yet (see "Storing a secret").
4. Ask the user to run `keyhole apply` in the project and to answer the approval dialogs. Changes to `keyhole.json` take effect only after `keyhole apply`.
5. The new servers appear in the harness. Some harnesses only pick them up after a restart or reload.
6. Call this server's `status` tool to check that each server is ready, or to see what it waits for and what to do next.

## Servers already applied

{{if .Servers}}This project's applied `keyhole.json` already has: {{range $i, $n := .Servers}}{{if $i}}, {{end}}`{{$n}}`{{end}}. Edit `keyhole.json` to add servers next to them; do not overwrite or drop them unless the user asks.{{else}}No keyhole.json has been applied for this project yet (or it lists no servers). Create `keyhole.json` in the project root, or extend it if one exists but has not been applied.{{end}}

## Format

```json
{
  "mcpServers": {
    "github": {
      "command": "github-mcp-server",
      "args": ["stdio"],
      "env": { "GITHUB_PERSONAL_ACCESS_TOKEN": "${op://Private/GitHub/token}" }
    }
  }
}
```

A **local** server is run by keyhole as a process:

- `command`: the executable. A bare name is looked up on the keyhole daemon's PATH, which can differ from your shell's.
- `args`: its arguments.
- `env`: its environment. This is where references go.
- `envFrom`: a list of `op-env:<environment>` entries, each importing a whole 1Password Environment. `env` overrides them.
- `cwd`: the working directory. Relative paths are relative to the project. The default is the project directory.

A **remote** server is reached over Streamable HTTP:

- `url`: the server's URL.
- `headers`: headers keyhole adds to every request. References are allowed here.
- `type`: `"http"`. It is implied by `url`, as `"stdio"` is by `command`.

`shared: true` lets projects whose resolved server is identical share one process. It needs an absolute `cwd`.

Server names match `^[A-Za-z0-9_-]{1,64}$`. `keyhole` is reserved for this built-in server.

## References

A reference is `${<scheme>:<ref>}` inside a string. `$${` writes a literal `${`. A bare `${VAR}` is an error. Schemes in this keyhole daemon:

{{range .Schemes}}- `{{.Scheme}}` ({{.Syntax}}): {{if .Enabled}}enabled{{else}}not enabled; the user enables `[providers.{{.Table}}]` in the keyhole config and restarts the daemon{{end}}
{{end}}
References are allowed in `env`, `args`, `url` and `headers`, but put them in `env` (or `headers`), not `args`: resolved arguments are visible to every local user through `ps`.

Use only references the user has confirmed exist, or names you agree on with them. `validate` never checks whether a secret exists. A missing secret makes the server fail when it first starts, with an error naming the reference.

## Storing a secret

These are steps for the user; you never handle the value.

- OS keyring: the user runs `keyhole secret set <account>` and types the value. Reference it as `${keyring:<account>}`.
- 1Password: the user creates the item in 1Password. Reference it as `${op://<vault>/<item>/<field>}`; for a 1Password Environment, use `envFrom: ["op-env:<environment>"]` or `${op-env:<environment>/<VAR>}`.
- The user can check a reference without starting a server: `keyhole secret test '<reference>'` prints only the value's size.

## Examples

A server started with npx, its token in the OS keyring:

```json
{
  "mcpServers": {
    "linear": {
      "command": "npx",
      "args": ["-y", "linear-mcp-server"],
      "env": { "LINEAR_API_KEY": "${keyring:linear-api-key}" }
    }
  }
}
```

A remote server with a bearer token from 1Password:

```json
{
  "mcpServers": {
    "docs": {
      "type": "http",
      "url": "https://mcp.example.com/mcp",
      "headers": { "Authorization": "Bearer ${op://Private/Docs/token}" }
    }
  }
}
```

A database server shared across projects, its variables from a 1Password Environment:

```json
{
  "mcpServers": {
    "db": {
      "command": "uvx",
      "args": ["postgres-mcp"],
      "envFrom": ["op-env:dev-database"],
      "cwd": "/tmp",
      "shared": true
    }
  }
}
```

## When something fails

If a call to one of this project's servers fails, or a server is missing, call this server's `status` tool: it says what state each server is in and what to do next. Changes to `keyhole.json` need `keyhole apply` first. Never retry a server the user has denied without asking them first.
