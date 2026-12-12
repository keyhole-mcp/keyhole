# 0005. Threat model tiers and the GUI approval gate

Status: Accepted

## Context

keyhole must keep secrets out of files and git, and must not become a secret oracle for an LLM agent (possibly prompt-injected, with shell access). Agents run sandboxed only sometimes, so guarantees depend on the environment.

## Decision

- Guarantees come in two tiers. Without a sandbox: no secrets in files, secrets resolve only for user-approved specs, the harness file holds no secrets, 1Password still demands its own per-app authorization. Only with a sandbox: hidden backend env, unreadable keyring items, tamper-proof daemon files. A determined same-UID attacker can defeat any user-space daemon; the gate stops opportunistic exfiltration.
- Before any secret is resolved for a server spec, a native GUI dialog (osascript, zenity or kdialog) asks the human. The dialog shows project, command, args, cwd, executable with a sha256 prefix and the reference names (never values). Dialog text is sanitized (control characters stripped, lines and lists truncated) and rendered without markup.
- Stdio executables are pinned: the approval key is profile, server, spec hash and the executable's sha256. Launchers and interpreters (npx, node, python, sh, ...) cannot be pinned and trigger an explicit warning.
- Only an explicit Deny counts toward the rate limit: after 3 denials of the same key the gate answers `ErrAutoDenied` without asking. Timeouts and a missing GUI are not denials.
- Without a GUI, `approval.headless = "deny"` (default) refuses; `"cli"` queues requests until approved from the command line.
- Concurrent requests for the same key share one dialog.

## Consequences

Secret use needs a human present, and a swapped binary or edited spec re-prompts. Headless hosts need `cli` mode. Launcher-based servers get weaker pinning, which the dialog states.
