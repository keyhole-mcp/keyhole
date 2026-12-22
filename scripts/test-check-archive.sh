#!/bin/sh
# Tests scripts/check-archive.sh against archives built from a tiny Go
# program for linux/amd64 and darwin/arm64 (no CGO, so any host builds both).
set -u
cd "$(dirname "$0")/.." || exit 1
script=$PWD/scripts/check-archive.sh
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
fail=0
bad() { echo "FAIL: $*"; fail=1; }

mkdir -p "$tmp/src"
printf 'module example.com/hello\n\ngo 1.22\n' >"$tmp/src/go.mod"
printf 'package main\n\nfunc main() {}\n' >"$tmp/src/main.go"

checksum() {
	if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1" >"$1.sha256"; else shasum -a 256 "$1" >"$1.sha256"; fi
}

# archive <name> <goos> <goarch> [files to leave out]
archive() {
	stage="$tmp/stage-$1"
	mkdir -p "$stage"
	(cd "$tmp/src" && CGO_ENABLED=0 GOOS=$2 GOARCH=$3 GOFLAGS=-mod=mod go build -o "$stage/keyhole" .) || exit 1
	for f in README.md LICENSE THIRD_PARTY_LICENSES; do echo "$f" >"$stage/$f"; done
	[ $# -lt 4 ] || rm -f "$stage/$4"
	(cd "$tmp/out" && tar -C "$stage" -czf "keyhole_$1.tar.gz" . && checksum "keyhole_$1.tar.gz")
}
mkdir -p "$tmp/out"
archive 1.0.0_linux_amd64 linux amd64
archive 1.0.0_darwin_arm64 darwin arm64
archive 1.0.0_linux_arm64 linux arm64
# A linux/arm64 binary in an archive named for linux/amd64.
archive 5.0.0_linux_amd64 linux arm64
# A darwin/arm64 binary in an archive named for darwin/amd64.
archive 2.0.0_darwin_amd64 darwin arm64
archive 3.0.0_linux_amd64 linux amd64 THIRD_PARTY_LICENSES
archive 4.0.0_linux_amd64 linux amd64
# A checksum file for other content, so only the checksum step can reject it.
sed 's/^[0-9a-f]\{8\}/00000000/' "$tmp/out/keyhole_4.0.0_linux_amd64.tar.gz.sha256" >"$tmp/sum"
mv "$tmp/sum" "$tmp/out/keyhole_4.0.0_linux_amd64.tar.gz.sha256"

check() { (cd "$tmp/out" && sh "$script" "$@") >"$tmp/log" 2>&1; }

check 1.0.0 linux amd64 || bad "linux/amd64 archive rejected: $(cat "$tmp/log")"
check 1.0.0 darwin arm64 || bad "darwin/arm64 archive rejected: $(cat "$tmp/log")"
check 1.0.0 linux arm64 || bad "linux/arm64 archive rejected: $(cat "$tmp/log")"
if check 5.0.0 linux amd64; then bad "arm64 ELF accepted as linux/amd64"; fi
if check 2.0.0 darwin amd64; then bad "arm64 binary accepted as darwin/amd64"; fi
grep -q 'want darwin/amd64' "$tmp/log" || bad "wrong-arch error does not name the target: $(cat "$tmp/log")"
if check 3.0.0 linux amd64; then bad "archive without THIRD_PARTY_LICENSES accepted"; fi
grep -q 'missing THIRD_PARTY_LICENSES' "$tmp/log" || bad "missing-file error does not name the file: $(cat "$tmp/log")"
if check 4.0.0 linux amd64; then bad "archive with a wrong checksum accepted"; fi
if check 1.0.0 linux; then bad "two arguments accepted"; fi
grep -q usage "$tmp/log" || bad "two arguments: no usage message: $(cat "$tmp/log")"

[ "$fail" -eq 0 ] && echo "check-archive tests passed"
exit "$fail"
