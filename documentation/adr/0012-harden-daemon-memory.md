# 0012. Harden daemon memory

Status: Accepted

## Context

The daemon caches resolved secrets in memory. An unsandboxed process of the same user, such as an agent, could read them with ptrace, `/proc/<pid>/mem` or a core file. Approval and sandbox tiers (0005) did not cover this path.

## Decision

`keyhole daemon` calls `harden.Process()` before anything else, and exits non-zero if it fails. On Linux it sets `PR_SET_DUMPABLE=0`, which blocks ptrace attach and makes `/proc/<pid>/` files root-owned. On macOS it calls `ptrace(PT_DENY_ATTACH)`. Both set `RLIMIT_CORE=0`; the systemd unit has `LimitCORE=0` and the launchd plist sets core soft and hard limits to 0. Dumpable resets on execve, so backend processes are unaffected; their environments stay in the sandbox tier.

## Consequences

On Linux, same-user processes cannot read daemon memory or cached secrets through ptrace, `/proc/<pid>/mem` or a core file. On macOS, `PT_DENY_ATTACH` blocks ptrace attach only; `task_for_pid`-based readers (a debugger granted Developer Tools access, or root) are not blocked. Root, swap and unzeroed expired values in Go memory are not covered; docs recommend encrypted swap or zram and optionally `kernel.yama.ptrace_scope=1`. Debugging the daemon with gdb or delve needs a temporary build without the call. The daemon no longer reads its own `/proc` entries, so non-dumpable ownership breaks none of its own reads.

1Password desktop-app authorization works, but on Linux 1Password cannot read the daemon's `/proc/<pid>/exe` (observed with 1Password 8.12.48 on Fedora): its prompt shows "Unknown Application" for the systemd service and the terminal app when the daemon runs from a terminal. The daemon logs a line each time it creates a 1Password desktop client, which normally makes 1Password prompt, and the docs explain how to match the prompt to keyhole.

Considered and rejected: stay dumpable when `kernel.yama.ptrace_scope >= 1`, so 1Password can name keyhole. Yama blocks ptrace attach and `/proc/<pid>/mem`, but not `perf_event_open`. With `perf_event_paranoid <= 2` (the upstream and Fedora default; level 3 exists only in Debian and Ubuntu kernels), a same-user process can sample about 64 KiB from each thread's stack pointer, which in Go can include heap objects. That would expose what lives only in the daemon: cached values, other profiles' values, remote servers' URL and header secrets, and the 1Password session. A clearer prompt is not worth that, so the daemon stays non-dumpable on Linux in every configuration.
