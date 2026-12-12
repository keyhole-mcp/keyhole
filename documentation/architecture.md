# Architecture

Current state of keyhole. Decisions and their rationale are recorded in [adr/](adr/README.md).

## Components

- `cmd/keyhole`: single binary; cobra root command with client and daemon subcommands.
- `internal/version`: build version injected with ldflags.

Planned components (each is documented here when it lands):

- `internal/paths`, `internal/config`: platform paths and configuration.
- `internal/control`: control API over a Unix domain socket (HTTP/JSON).
- `internal/profile`: per-project profiles and apply lifecycle.
- `internal/subst`: `${scheme:ref}` reference parsing and substitution.
- `internal/approval`: native GUI approval gate.
- `internal/secrets` (+ `keyring`, `onepassword`): secret providers; values are `secrets.Value`.
- `internal/backend`: stdio/HTTP bridges, shared mux, lifecycle, idle stop.
- `internal/proxy`: router, bearer auth, Origin/Host checks.
- `internal/harness` (+ `claudecode`, `codex`): harness config emitters.
- `internal/service`: systemd user service and launchd LaunchAgent.

## Threat model

keyhole defends against secrets landing in files, git or backups, and against an agent (an LLM with shell access, possibly prompt-injected) reading or exfiltrating them.

Without a sandbox: no secrets in any file; secrets are resolved only for user-approved specs via the GUI gate; the harness file holds no secrets; with 1Password, other processes cannot read the vault without 1Password's per-app authorization.

Only with a sandbox: backend env hidden from `/proc/<pid>/environ`; keyring items unreadable via `secret-tool`/`security`; daemon binary, unit and state files protected from tampering. A determined same-UID, unsandboxed attacker can defeat any user-space daemon.
