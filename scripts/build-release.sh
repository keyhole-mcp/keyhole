#!/bin/sh
# Build and package one release binary: build-release.sh <version> <os> <arch>
# Writes keyhole_<version>_<os>_<arch>.tar.gz in the cwd; for linux also
# keyhole_<version>_linux_<arch>.deb and .rpm (packaging/nfpm.yaml). Each
# file gets a .sha256 file next to it. Each ships README.md, LICENSE and
# THIRD_PARTY_LICENSES (scripts/third-party-licenses.sh, from vendor/).
# CGO is required for 1Password desktop-app auth; set CGO_ENABLED=0 to override.
set -eu

# nfpm, pinned exactly; `go run` verifies the module against the Go
# checksum database.
NFPM=github.com/goreleaser/nfpm/v2/cmd/nfpm@v2.49.2

[ $# -eq 3 ] || { echo "usage: $0 <version> <os> <arch>" >&2; exit 2; }
version=$1 os=$2 arch=$3

if [ -z "${CGO_ENABLED:-}" ]; then
	if command -v gcc >/dev/null 2>&1 || command -v clang >/dev/null 2>&1 || command -v "${CC:-cc}" >/dev/null 2>&1; then
		CGO_ENABLED=1
	else
		CGO_ENABLED=0
		echo "warning: no C compiler found; building with CGO_ENABLED=0. 1Password desktop-app auth will not work in this binary (service-account auth only)." >&2
	fi
fi
export CGO_ENABLED

name=keyhole_${version}_${os}_${arch}
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT
mkdir "$stage/$name"

GOOS=$os GOARCH=$arch go build -trimpath \
	-ldflags "-s -w -X github.com/keyhole-mcp/keyhole/internal/version.Version=$version" \
	-o "$stage/$name/keyhole" ./cmd/keyhole
cp README.md LICENSE "$stage/$name/"
sh scripts/third-party-licenses.sh vendor "$(go env GOROOT)" >"$stage/$name/THIRD_PARTY_LICENSES"

checksum() {
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum "$1" >"$1.sha256"
	else
		shasum -a 256 "$1" >"$1.sha256"
	fi
	echo "$1"
}

tar -C "$stage/$name" -czf "$name.tar.gz" .
checksum "$name.tar.gz"

[ "$os" = linux ] || exit 0
for p in deb rpm; do rm -f "$name.$p" "$name.$p.sha256"; done
if ! command -v objdump >/dev/null 2>&1; then
	echo "warning: objdump not found (install binutils); skipping the .deb and .rpm packages" >&2
	exit 0
fi
if [ "$CGO_ENABLED" = 0 ]; then
	echo "warning: built with CGO off; skipping the .deb and .rpm packages" >&2
	exit 0
fi
# The packages depend on the newest glibc symbol version the binary uses,
# so a package manager refuses to install it where it cannot start.
glibc=$(objdump -T "$stage/$name/keyhole" | grep -o 'GLIBC_[0-9.]*' | sed 's/^GLIBC_//' | sort -uV | tail -n 1)
if [ -z "$glibc" ]; then
	echo "warning: objdump found no glibc symbol versions in the binary; skipping the .deb and .rpm packages" >&2
	exit 0
fi
mkdir "$stage/pkg" "$stage/pkg/doc"
cp "$stage/$name/keyhole" "$stage/pkg/"
cp "$stage/$name/README.md" "$stage/$name/LICENSE" "$stage/$name/THIRD_PARTY_LICENSES" "$stage/pkg/doc/"
for p in deb rpm; do
	KEYHOLE_VERSION=$version KEYHOLE_ARCH=$arch KEYHOLE_STAGE=$stage/pkg KEYHOLE_GLIBC=$glibc \
		CGO_ENABLED=0 GOOS= GOARCH= GOFLAGS= go run "$NFPM" package \
		--config packaging/nfpm.yaml --packager "$p" --target "$name.$p" >&2
	checksum "$name.$p"
done
