#!/bin/sh
# Build and package one release binary: build-release.sh <version> <os> <arch>
# Writes keyhole_<version>_<os>_<arch>.tar.gz and a .sha256 file in the cwd.
# CGO is required for 1Password desktop-app auth; set CGO_ENABLED=0 to override.
set -eu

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
for f in README.md LICENSE; do
	if [ -f "$f" ]; then cp "$f" "$stage/$name/"; fi
done

tar -C "$stage/$name" -czf "$name.tar.gz" .
if command -v sha256sum >/dev/null 2>&1; then
	sha256sum "$name.tar.gz" >"$name.tar.gz.sha256"
else
	shasum -a 256 "$name.tar.gz" >"$name.tar.gz.sha256"
fi
echo "$name.tar.gz"
