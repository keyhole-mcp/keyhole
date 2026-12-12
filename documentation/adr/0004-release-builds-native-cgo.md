# 0004. Release builds on native runners with CGO

Status: Accepted (supersedes the GoReleaser part of ADR 0001)

## Context

The 1Password SDK's desktop-app auth needs CGO (see ADR 0003); a `CGO_ENABLED=0` binary returns an error at runtime. GoReleaser OSS cannot split builds across native runners (`--split` is Pro-only), so it cannot produce CGO binaries for darwin and linux/arm64 from one job.

## Decision

- semantic-release still creates the tag and GitHub Release. A `build` job then runs on a native runner per target (linux/amd64, linux/arm64, darwin/arm64, darwin/amd64 via clang `-arch x86_64`), checks out the release tag and calls `scripts/build-release.sh <version> <os> <arch>`.
- The script builds with `CGO_ENABLED=1`, packages `keyhole_<version>_<os>_<arch>.tar.gz` with a `.sha256` file, and the job uploads both with `gh release upload --clobber`.
- `make release-snapshot` runs the same script for the host platform. Without a C compiler the script warns and builds with CGO off.
- GoReleaser and `.goreleaser.yaml` are removed.

## Consequences

One script is the single source of build truth. Releases need arm runners and macOS runners; a failed matrix leg leaves a release with missing assets that a rerun fills in (`--clobber`).
