# 0005. Threat model tiers and the GUI approval gate

Status: Accepted, amended by 0016, 0027

## Context

keyhole must keep secrets out of files and git, and must not become a secret oracle for an LLM agent (possibly prompt-injected, with shell access). Agents run sandboxed only sometimes, so guarantees depend on the environment.

## Decision

- Guarantees come in two tiers. Without a sandbox: no secrets in files, secrets resolve only for user-approved specs, the harness file holds no secrets, 1Password still demands its own per-app authorization. Only with a sandbox: hidden backend env, unreadable keyring items, tamper-proof daemon files. A determined same-UID attacker can defeat any user-space daemon; the gate stops opportunistic exfiltration.
- Every stdio server, with or without secret references, and every server that references secrets goes through the gate before it starts or any secret is resolved: a native GUI dialog (osascript, zenity or kdialog) asks the human. The dialog programs never come from the daemon's `PATH`: macOS runs `/usr/bin/osascript`; Linux looks up `zenity`, `kdialog` and `systemctl` only in `/usr/bin`, `/bin`, `/usr/local/bin` and `/run/current-system/sw/bin`, and only accepts a file (after resolving symlinks) that is owned by root and not group or world writable, in a directory with the same properties. If none qualifies there is no GUI. Gating every local process means reaching the control socket never starts a command without a dialog. Remote HTTP servers without references start no process and hold no secrets, so they skip the gate. The check runs at apply time and on every backend acquire. The dialog shows project, command, args, cwd, executable with a sha256 prefix and the reference names (never values), or "no secret references". Dialog text is sanitized (control characters stripped, lines and lists truncated) and rendered without markup.
- Stdio executables are pinned: the approval key is profile, server, spec hash and the executable's sha256. Launchers and interpreters (npx, node, python, sh, ...) cannot be pinned and trigger an explicit warning.
- Only an explicit Deny counts toward the rate limit: after 3 denials of the same key the gate answers `ErrAutoDenied` without asking. Timeouts and a missing GUI are not denials.
- Without a GUI, `approval.headless = "deny"` (default) refuses; `"cli"` queues requests until approved from the command line.
- Denials are also counted per profile and server across spec variants; at the limit every spec of that pair is auto-denied until `Revoke`. Only one dialog is visible at a time, and concurrent requests for the same key share one dialog.
- The dialog shows every field that decides where secrets go (url, env, headers, envFrom, executable and its symlink target) and warns about env names that change what code runs (PATH, LD_*, NODE_OPTIONS, ...). Only printable characters are shown, so separators and blank fillers cannot forge lines. The default button is Deny: zenity uses `--default-cancel`; kdialog has no such option, so with kdialog the default button is the toolkit's (residual risk: an accidental Enter may approve).

## Limits

- `headless = "cli"` gives no protection against an unsandboxed agent: the agent can run the same CLI command to approve its own request. It exists for headless hosts where no human-facing dialog is possible.
- `Revoke` through the control socket resets denial counters; any same-UID caller can do it, so the rate limit only slows opportunistic abuse.
- Backend stderr is logged at info, so a backend that prints a secret to stderr puts it in the daemon log on disk; `log_level = "warn"` drops those lines.
- On Linux the dialog takes `DISPLAY`, `WAYLAND_DISPLAY` and `XAUTHORITY` from the systemd user manager's environment, read at each dialog; `XDG_RUNTIME_DIR` and `DBUS_SESSION_BUS_ADDRESS` come from the daemon's own environment. Any same-UID process that reaches the user manager can change that environment (`systemctl --user set-environment`), so an unsandboxed agent could point dialogs at a display it controls. That is the same tier as restarting the daemon with a modified environment. Only a sandbox prevents it, and only if it denies the agent the systemd user manager (`$XDG_RUNTIME_DIR/systemd/private`) and the session bus (`$XDG_RUNTIME_DIR/bus`) as well as the control socket and keyhole's config and state directories.
- Dialog programs come only from root-owned system directories, so a fake dialog that exits 0 cannot be planted in a user-writable directory. Backend commands are still found through the daemon's `PATH`, which usually starts with user-writable directories (`~/.local/bin`, `~/go/bin`, `/opt/homebrew/bin`). Pinning asks again when such a binary changes, but the dialog then shows the new path, or the same path with a new hash when the binary was overwritten in place, which a user may approve by mistake. A sandbox should therefore also deny the agent writes to the directories on the daemon's `PATH`.
- The executable is hashed and later executed in separate steps. The backend must exec `Request.Executable` (the hashed, symlink-resolved path); a same-UID attacker can still swap the file between hashing and exec.

## Consequences

Secret use and every local process need a human present: one dialog per stdio server per daemon start, including servers without secrets. A swapped binary or edited spec re-prompts. Headless hosts need `cli` mode. Launcher-based servers get weaker pinning, which the dialog states.
