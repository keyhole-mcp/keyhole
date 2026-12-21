# 0024. Public repository: Apache-2.0, shipped third-party licenses, automated supply-chain checks

Status: Accepted

## Context

The repository goes public. It needs a license before anyone else can use the code, and the release assets redistribute the code of every vendored module and of the Go standard library, whose licenses require their texts to travel with the binary (and the NOTICE files of Apache-licensed modules). Dependency and action updates were manual (0014), so a vulnerable dependency stayed until someone noticed it. GitHub's dependency review, code scanning, Scorecard publishing and artifact attestations are free only for public repositories.

## Decision

- keyhole is licensed under Apache-2.0 (`LICENSE`, the unmodified license text); the `.deb` and `.rpm` packages declare it.
- `scripts/third-party-licenses.sh` writes `THIRD_PARTY_LICENSES` from `vendor/modules.txt`: the Go standard library's `LICENSE` and `PATENTS`, then for every module with vendored packages each license, copyright, notice and patents file `go mod vendor` copied into its directory: at the module root, and in package directories that hold code copied from elsewhere under its own license (such as go-keyring's `internal/shellescape`), but not in the directory of another vendored module nested inside it. It fails, naming the module, when one has no license file at its root. `scripts/build-release.sh` puts it, `LICENSE` and `README.md` in every tarball and package, and `scripts/check-packages.sh` and CI's archive check require them.
- Dependabot opens weekly grouped version updates for Go modules (it re-vendors), GitHub Actions (keeping the SHA pins and version comments of 0014) and the release tooling in `release/`. Commit types follow what a change ships: `fix(deps)` for Go modules (a patch release), `ci(deps)` for actions, `build(deps)` for release tooling. Its pull requests go through the review process like any other.
- `govulncheck`, pinned in the Makefile, checks the code built for Linux and for macOS on every pull request, push to `main` and weekly (`vulncheck.yml`). `actions/dependency-review-action` fails a pull request that adds a vulnerable dependency or one under a license outside the allowlist in `.github/dependency-review-config.yml` (permissive licenses; a few release-tooling packages under other licenses are allowed by name). OpenSSF Scorecard runs on `main` and weekly, publishes its results for the README badge and uploads them to code scanning.
- The release build attests SLSA build provenance for each uploaded tarball and package with `actions/attest`, before the upload; users verify an asset with `gh attestation verify`.

This amends 0014 (updates arrive as Dependabot pull requests instead of only by hand) and 0023 (the packages also contain `LICENSE` and `THIRD_PARTY_LICENSES`).

## Consequences

A new dependency without a license file, or with a non-permissive license, fails the release build or the pull request. Dependabot pull requests add a weekly review load, and every Go module update makes a patch release. The `govulncheck` and golangci-lint versions in the Makefile are still bumped by hand. Dependency review and Scorecard skip themselves while the repository is private, and the release build's attestation step works only once it is public, so nothing that releases may merge before then.
