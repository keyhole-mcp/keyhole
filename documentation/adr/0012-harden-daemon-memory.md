# 0012. Harden daemon memory

Status: Accepted

## Context

The daemon caches resolved secrets in memory. An unsandboxed process of the same user, such as an agent, could read them with ptrace, `/proc/<pid>/mem` or a core file. Approval and sandbox tiers (0005) did not cover this path.

## Decision

`keyhole daemon` calls `harden.Process()` before anything else, and exits non-zero if it fails. On Linux it sets `PR_SET_DUMPABLE=0`, which blocks ptrace attach and makes `/proc/<pid>/` files root-owned. On macOS it calls `ptrace(PT_DENY_ATTACH)`. Both set `RLIMIT_CORE=0`; the systemd unit has `LimitCORE=0` and the launchd plist sets core soft and hard limits to 0. Dumpable resets on execve, so backend processes are unaffected; their environments stay in the sandbox tier.

## Consequences

On Linux, same-user processes cannot read daemon memory or cached secrets through ptrace, `/proc/<pid>/mem` or a core file. On macOS, `PT_DENY_ATTACH` blocks ptrace attach only; `task_for_pid`-based readers (a debugger granted Developer Tools access, or root) are not blocked. Root, swap and unzeroed expired values in Go memory are not covered; docs recommend encrypted swap or zram and optionally `kernel.yama.ptrace_scope=1`. Debugging the daemon with gdb or delve needs a temporary build without the call. The daemon no longer reads its own `/proc` entries, so non-dumpable ownership breaks none of its own reads. Compatibility with 1Password desktop-app authorization on Linux is unverified: the 1Password app may identify the connecting process through `/proc/<pid>/exe`, which non-dumpable makes unreadable to it. It must be checked manually (AGENTS.md, "Testing rules"); if it breaks, the fix is to drop only `PR_SET_DUMPABLE` on Linux and document `ptrace_scope`, not to drop hardening silently.
