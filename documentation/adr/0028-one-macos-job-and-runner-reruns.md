# 0028. One macOS job per CI run, automatic re-runs when no runner is free

Status: Accepted

## Context

0025 runs `test` on `macos-latest` and the darwin/arm64 and darwin/amd64 release builds as separate `release-build` legs, so each CI run needs three macOS runners, and `ci-ok` passes only when all three get one. In December 2026 GitHub cancelled 28 macOS arm64 jobs in two days with "The job was not acquired by Runner of type hosted even after multiple attempts", annotated "Due to capacity constraints, jobs targeting macOS arm64 runners may experience longer queue times". Each such run had to be re-run by hand until every macOS job got a runner. The release workflow's darwin builds are exposed the same way, and a release whose build is cancelled stays a draft. Intel macOS runners had capacity, but `macos-15-intel` is GitHub's last Intel image, and most users run arm64. Larger runners are billed even in public repositories, and building darwin on Linux would need Apple's SDK for the CGO code.

## Decision

- The macOS `test` job also builds and checks both darwin release archives (arm64 natively, amd64 as the CGO cross-build release.yml uses). `release-build` keeps only the Linux targets. A CI run needs one macOS runner.
- `scripts/check-archive.sh` checks every release archive in CI: its files, that the binary is built for the archive's OS and architecture, and its checksum.
- A workflow, `rerun-no-runner.yml`, runs when a CI or Release run ends failed or cancelled. If any of its jobs was cancelled because no runner picked it up (by the job's annotation), it re-runs the run's failed jobs, at most until the third re-run. It leaves runs from forks alone, and a pull request's run once the branch has a newer commit, since re-running it would cancel the newer run through CI's concurrency group.
- release.yml keeps its four build legs; its no-runner cancellations are re-run by the same workflow.

This amends 0025.

## Consequences

A runner shortage delays a run instead of failing it, and a person re-runs it only after the third automatic re-run. The macOS job runs longer, since the builds follow the tests, but fewer macOS jobs queue for the Free plan's five concurrent ones. The release build on darwin is no longer a separate check in CI: a darwin build failure shows as `test (macos-latest)` failing. The re-run workflow holds `actions: write`, but checks out only the default branch and runs only its own script.
