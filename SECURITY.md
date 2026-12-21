# Security policy

## Supported versions

Only the latest release gets security fixes. Releases are cut from `main` by semantic-release, and older releases get no backports: upgrade to the latest release to get a fix.

## Reporting a vulnerability

Report vulnerabilities privately through GitHub's private vulnerability reporting: open [a new security advisory](https://github.com/keyhole-mcp/keyhole/security/advisories/new) for this repository. Do not open a public issue, pull request or discussion for a vulnerability.

Include what you can of:

- the keyhole version (`keyhole --version`), the OS and architecture;
- the steps to reproduce, and what an attacker gains;
- whether the issue is already public.

Never include real secrets: use dummy values in examples and logs.

The report stays private while it is assessed and fixed. Once a fixed release is out, the advisory is published with credit to the reporter, unless they ask otherwise.

## Scope

keyhole's threat model is in [README.md](README.md#what-keyhole-guarantees) and [ADR 0005](documentation/adr/0005-threat-model-and-approval-gate.md). Behaviour listed there as a known limit, such as what an unsandboxed agent running as the same user can do, is not a vulnerability by itself; a way around a guarantee the README makes is.
