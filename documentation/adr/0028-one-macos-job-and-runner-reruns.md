# 0028. One macOS job per CI run, automatic re-runs when no runner is free

Status: Accepted

## Context

0025 runs `test` on `macos-latest` and the darwin/arm64 and darwin/amd64 release builds as separate `release-build` legs, so each CI run needs three macOS runners, and `ci-ok` passes only when all three get one. In December 2026 GitHub cancelled 28 macOS arm64 jobs in two days with "The job was not acquired by Runner of type hosted even after multiple attempts", annotated "Due to capacity constraints, jobs targeting macOS arm64 runners may experience longer queue times". Each such run had to be re-run by hand until every macOS job got a runner. The release workflow's two darwin build jobs, both on the arm64 runner already, are exposed the same way, and a release whose build is cancelled stays a draft. Intel macOS runners had capacity, but `macos-15-intel` is GitHub's last Intel image, and most users run arm64. Larger runners are billed even in public repositories, and building darwin on Linux would need Apple's SDK for the CGO code.

## Decision

- The macOS `test` job also builds and checks both darwin release archives (arm64 natively, amd64 as the CGO cross-build release.yml uses). `release-build` keeps only the Linux targets. A CI run needs one macOS runner.
- `scripts/check-archive.sh` checks every release archive in CI: its files, that the binary is built for the archive's OS and architecture, and its checksum.
- A workflow, `rerun-no-runner.yml`, runs when a CI or Release run ends failed or cancelled. It re-runs the run's failed jobs only when some were cancelled because no runner picked them up (by the job's annotation) and every other unsuccessful job is `ci-ok`; a real failure, a failed `release` job or a cancellation for another reason is left to a person, so a flaky test cannot pass unnoticed. It waits for each new attempt and decides again, up to three re-runs, rather than relying on the attempt's completion to start it again: a re-run started with `GITHUB_TOKEN` may not fire `workflow_run`, so a CI run on `main` that passes after a re-run may start no Release run. The workflow then checks that one started and fails if none did. It leaves runs from forks alone, and a pull request's run once the branch has a newer commit, since re-running it would cancel the newer run through CI's concurrency group.
- release.yml builds per runner instead of per target: one job builds both darwin targets on the arm64 runner, so a release also needs one macOS runner. The binaries are built as before. Each build job also runs `check-archive.sh`. Its no-runner cancellations are re-run by the same workflow.

This amends 0025, and 0004's build legs in CI and release.

## Consequences

A runner shortage delays a run instead of failing it, and a person steps in only when the re-run workflow fails: after the third re-run, or when no release followed a re-run on `main`. Its job can wait for hours on a free Linux runner. The macOS jobs run longer, since the CI builds follow the tests and the release builds both targets one after the other, but fewer macOS jobs queue for the Free plan's five concurrent ones. The release build on darwin is no longer a separate check in CI: a darwin build failure shows as `test (macos-latest)` failing. The re-run workflow holds `actions: write`, but checks out only the default branch and runs only its own script.
