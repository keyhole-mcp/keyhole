# 0012. Approve every local server

Status: Accepted (amends 0005)

## Context

The gate only asked about servers that reference secrets. A stdio server without references started without a dialog. Anything that reached the control socket could therefore register a spec and make the daemon spawn an arbitrary command outside the agent's sandbox, with no user involvement. HTTP servers without references start no process and hold no secrets.

## Decision

Every stdio server goes through the approval gate, with or without references. Remote HTTP servers without references still skip it. The dialog is the same, shows command, arguments, working directory, resolved executable and environment, and says "no secret references" instead of listing secrets. Approval is keyed and pinned as before (profile, server, spec hash, executable sha256), so a changed binary asks again. The check runs at apply time and in `Acquire`.

Backend stderr is still logged at info. A backend that prints a secret to stderr puts it in the daemon log on disk; `log_level = "warn"` drops those lines. The docs state this plainly.

## Consequences

Reaching the control socket no longer starts a process without a dialog. Users see one dialog per stdio server per daemon start (approvals are in memory only, see 0006), including servers that need no secrets, so there are more prompts. With `approval.headless = "cli"` any same-UID process can still approve, as before.
