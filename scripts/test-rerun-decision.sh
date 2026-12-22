#!/bin/sh
# Tests scripts/rerun-decision.sh with job lists as unsuccessful-jobs.sh
# prints them.
set -u
cd "$(dirname "$0")/.." || exit 1
fail=0
bad() { echo "FAIL: $*"; fail=1; }
t=$(printf '\t')

decide() { printf '%b' "$1" | sh scripts/rerun-decision.sh; }

# expect <want> <description> <job list>
expect() {
	got=$(decide "$3") || got="error: $got"
	case $got in
	"$1"*) ;;
	*) bad "$2: got '$got', want '$1...'" ;;
	esac
}

expect rerun "macOS jobs without a runner, ci-ok failed because of them" \
	"no-runner${t}test (macos-latest)\nno-runner${t}release-build (macos-latest, darwin, arm64)\nother${t}ci-ok\n"
expect rerun "a release build leg without a runner, publish skipped" \
	"no-runner${t}build (macos-latest, darwin, arm64)\n"
expect stop "every job passed" ""
expect stop "a test failed as well" \
	"no-runner${t}test (macos-latest)\nother${t}test (ubuntu-latest)\nother${t}ci-ok\n"
expect stop "cancelled by a newer push" \
	"other${t}test (macos-latest)\nother${t}ci-ok\n"
expect stop "the release job failed" \
	"other${t}release\nno-runner${t}build (macos-latest, darwin, amd64)\n"
expect stop "only ci-ok failed" "other${t}ci-ok\n"
# The last line without a trailing newline still counts.
expect rerun "one line, no trailing newline" "no-runner${t}build (macos-latest, darwin, arm64)"
expect stop "a failure on the last line, no trailing newline" \
	"no-runner${t}test (macos-latest)\nother${t}test (ubuntu-latest)"
expect stop "blank lines only" "\n\n"
if printf 'bogus\n' | sh scripts/rerun-decision.sh >/dev/null 2>&1; then bad "malformed line accepted"; fi

[ "$fail" -eq 0 ] && echo "rerun-decision tests passed"
exit "$fail"
