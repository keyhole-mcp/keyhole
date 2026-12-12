#!/bin/sh
# Tests .githooks/commit-msg against accepted and rejected messages.
set -u
cd "$(dirname "$0")/.." || exit 1
hook=.githooks/commit-msg
tmp=$(mktemp)
trap 'rm -f "$tmp"' EXIT
fail=0

check() { # expected(0|1) message
	printf '%s\n' "$2" >"$tmp"
	if sh "$hook" "$tmp" >/dev/null 2>&1; then rc=0; else rc=1; fi
	if [ "$rc" != "$1" ]; then
		echo "FAIL: expected exit $1, got $rc for: $2"
		fail=1
	fi
}

check 0 'feat: add x'
check 0 'fix(proxy)!: y'
check 0 'chore(deps): bump'
check 0 "Merge branch 'a'"
check 0 'Revert "feat: x"'
check 0 'fixup! feat: x'
check 0 'squash! feat: x'
check 1 'added stuff'
check 1 'feat:no space'
check 1 'Feat: x'
check 1 'feat(): x'

# empty message
: >"$tmp"
if sh "$hook" "$tmp" >/dev/null 2>&1; then echo "FAIL: empty message accepted"; fail=1; fi

# comment lines are ignored; first real line is checked
printf '# comment\nfeat: ok\n' >"$tmp"
sh "$hook" "$tmp" >/dev/null 2>&1 || { echo "FAIL: comment line not ignored"; fail=1; }

[ "$fail" = 0 ] && echo "hooks: all checks passed"
exit "$fail"
