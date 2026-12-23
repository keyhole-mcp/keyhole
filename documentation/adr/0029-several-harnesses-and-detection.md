# 0029. Several harnesses per project, found by detection

Status: Accepted

## Context

`keyhole apply` wrote one harness file, Claude Code's unless `--harness` said otherwise (ADR 0011). In a Codex or Cursor project that is a file the harness does not read, and people who share a repository, or one person, may use several harnesses in it. The profile held one harness and one list of managed names, which did not say whose file it described: after a change of harness, a user's own entry with a managed name was overwritten or removed without `--force`.

## Decision

- `--harness` takes several values. All chosen files are written or none, and only then are the managed names recorded.
- A profile holds managed names per harness. The harness stays out of the profile id: all harnesses of a project share its endpoints, token, approvals and backends.
- `--harness` adds harnesses to a project and never drops one, so a script may run one apply per harness. `keyhole remove` drops them all.
- The default is `auto`: every harness applied before and every one detected, or `claude-code` when there is none.
- Each emitter detects its own harness (`Emitter.Detect`). The rule is code, not a list of directory names, so an emitter can check whatever marks its harness.
- An entry whose URL is the very endpoint about to be written is keyhole's even when its name is not recorded, as after a prune or in profiles from before this decision.
- The client resolves `auto`; the daemon only stores harness names.

## Consequences

Most projects need no flag, and a mixed team gets every file from one apply. `auto` also writes files for harnesses a given user does not run. A conflict in one file stops the apply for all, until it is resolved, `--force` is given, or `--harness` leaves that harness out. `--out` works only with a single harness. A new emitter must define how it is detected.
