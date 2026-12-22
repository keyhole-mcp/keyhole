#!/bin/sh
# Checks a release archive from build-release.sh in the cwd:
# check-archive.sh <version> <os> <arch>. The tarball holds the binary,
# README.md, LICENSE and THIRD_PARTY_LICENSES, the binary is built for
# <os>/<arch>, and the .sha256 file matches.
set -eu

[ $# -eq 3 ] || { echo "usage: $0 <version> <os> <arch>" >&2; exit 2; }
name=keyhole_$1_$2_$3
os=$2 arch=$3

list=$(tar -tzf "$name.tar.gz")
for f in keyhole README.md LICENSE THIRD_PARTY_LICENSES; do
	printf '%s\n' "$list" | grep -qx "./$f" || { echo "$name.tar.gz: missing $f" >&2; exit 1; }
done

dir=$(mktemp -d)
trap 'rm -rf "$dir"' EXIT
tar -C "$dir" -xzf "$name.tar.gz" ./keyhole
case $os/$arch in
linux/amd64) want='ELF 64-bit.*x86-64' ;;
linux/arm64) want='ELF 64-bit.*(aarch64|ARM aarch64)' ;;
darwin/amd64) want='Mach-O 64-bit.*x86_64' ;;
darwin/arm64) want='Mach-O 64-bit.*arm64' ;;
*) echo "unknown target $os/$arch" >&2; exit 2 ;;
esac
kind=$(file -b "$dir/keyhole")
printf '%s\n' "$kind" | grep -Eq "$want" || { echo "$name.tar.gz: binary is '$kind', want $os/$arch" >&2; exit 1; }

if command -v sha256sum >/dev/null 2>&1; then
	sha256sum -c "$name.tar.gz.sha256" >/dev/null
else
	shasum -a 256 -c "$name.tar.gz.sha256" >/dev/null
fi
echo "$name.tar.gz: ok ($kind)"
