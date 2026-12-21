# 0023. Linux .deb and .rpm packages built with nfpm

Status: Accepted, amended by 0024

## Context

Installing keyhole needs either Go with a C compiler (`go install`) or a manual tarball install. Users of Debian, Ubuntu and Fedora expect a package their package manager can install, upgrade and remove. Package repositories (apt, dnf) and a Homebrew tap need signing keys and hosting; keyhole's own repository should hold neither a signing key nor a token for another repository.

## Decision

- `scripts/build-release.sh`, for `linux`, also builds `keyhole_<version>_linux_<arch>.deb` and `.rpm` from the same binary it puts in the tarball, each with a `.sha256` file. The packages are described in `packaging/nfpm.yaml` and built with nfpm, run as `go run github.com/goreleaser/nfpm/v2/cmd/nfpm@<version>` at an exact version, so the Go checksum database verifies it.
- The package version is the semantic-release version; a pre-release (`1.3.0-rc.1`) becomes `1.3.0~rc.1`, which Debian and RPM sort before `1.3.0`. The package revision (deb) and release (rpm) are `1`.
- The packages contain `/usr/bin/keyhole` and the README (and LICENSE, once there is one) under `/usr/share/doc/keyhole/`. They depend on glibc at least at the newest glibc symbol version the binary uses (`libc6 (>= X)`, `glibc >= X`, read from the binary with `objdump` at build time), so a package manager refuses an install where the binary could not start; a build without CGO skips the packages with a warning, and `check-packages.sh` and the `publish` asset check fail on their absence. They have no maintainer scripts and ship no systemd unit: `keyhole service install` stays the only way to set up the service, because the unit it writes captures the user's `PATH`, which a static packaged unit cannot.
- `scripts/check-packages.sh` checks the packages (names, checksums, version, architecture, glibc dependency, file list, no scripts, binary identical to the tarball's). CI's Linux `release-build` legs and the release workflow's Linux `build` legs run it. The release workflow uploads the packages to the draft release, and `publish` requires all sixteen assets.
- Asset names are a stable interface: a separate packages repository polls keyhole's latest release and builds the Homebrew formula and the signed apt and dnf repositories from these assets.

This amends 0004 (the script also builds packages) and 0018 (sixteen expected assets, not eight).

## Consequences

Users can install a downloaded `.deb` or `.rpm` now, and from apt, dnf and Homebrew once the packages repository exists. The packages are unsigned; signing happens in the packages repository's metadata. A package upgrade replaces the binary but does not restart a running daemon: users restart the service themselves. Removing the package leaves a unit installed by `keyhole service install` pointing at a missing binary; users run `keyhole service uninstall` first. The release build downloads nfpm's module on each run.
