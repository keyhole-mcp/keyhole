# 0029. Harness detection

Status: Accepted

## Context

`keyhole apply` wrote Claude Code's file unless `--harness` said otherwise (ADR 0011). In a Codex or Cursor project that is a file the harness does not read, so every caller, setup scripts included, had to know the harness. A repository can hold the directories of several harnesses, and a profile records one harness and one list of managed entries.

## Decision

- `--harness` defaults to `auto`. It takes the harness of the project's last apply, else the one detected in the project directory, else `claude-code`.
- Each emitter detects its own harness (`Emitter.Detect`). The rule is code, not a list of directory names, so an emitter can check whatever marks its harness.
- The last apply wins over detection, because the managed names belong to that harness's file and a directory that a teammate commits must not move the project.
- Several detected harnesses are an error that names them and asks for `--harness`. Guessing would write a token into a file nobody reads.
- The client resolves `auto`; the daemon and the profile only see the chosen harness.

## Consequences

Projects with one harness need no flag, and existing projects keep their harness. The first apply in a project with several needs `--harness` once, also where it used to write Claude Code's file. A new emitter must define how it is detected. Writing several harnesses in one apply would need managed names per file.
