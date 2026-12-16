# 0010. Lazy backend start and profile pruning

Status: Accepted, amended by 0016

## Context

Projects declare servers in `keyhole.json` and apply them once; the daemon persists the profile so endpoint URLs and tokens survive restarts. Approvals live in memory only (ADR 0006). Starting every backend of every profile at daemon start would resolve secrets and show dialogs without anyone using them. Profiles of deleted or abandoned projects would otherwise accumulate forever, each with a valid endpoint token.

## Decision

- On `apply` the daemon validates the spec, runs the approval gate for every server that has references (so the dialog appears while the user is at the terminal; a remembered approval passes without a dialog, and a denied, revoked or restarted-daemon server is asked again), stops backends of removed or changed servers, stores the profile (keeping its token) and rebuilds the changed endpoints. A denied server still gets its URL; its calls fail until approved.
- Backends start lazily on the first MCP request, after the gate check, and stop after the idle timeout. After a daemon restart the persisted endpoints are served again and the first call asks for approval again.
- Profiles are pruned when their project directory is gone or they were unused for `prune_after` (default 30 days): at daemon start, every hour, and on `POST /v1/prune`. Pruning stops the profile's backends, closes its endpoints and deletes it from the store.

## Consequences

Starting the daemon touches no password manager and shows no dialog. The first call after a restart waits on a dialog. A project unused for longer than `prune_after` needs a new `apply`, which issues a new token and URL that the client rewrites into the harness file.
