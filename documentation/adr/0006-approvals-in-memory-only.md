# 0006. Approvals held in memory only

Status: Accepted

## Context

Persisted approvals would be a file the agent (same UID) could edit to approve itself, defeating the gate.

## Decision

Approvals and denial counters live only in the daemon's memory. They are never written to disk. A daemon restart forgets them, and `Revoke` drops them for a profile and server (also resetting denial counters).

## Consequences

Approvals cannot be forged by editing files. Users re-approve after every daemon restart, which costs convenience.
