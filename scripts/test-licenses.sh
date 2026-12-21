#!/bin/sh
# Tests scripts/third-party-licenses.sh against fixture vendor trees.
set -u
cd "$(dirname "$0")/.." || exit 1
script=scripts/third-party-licenses.sh
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
fail=0
bad() { echo "FAIL: $*"; fail=1; }

# A Go root with its license, and a vendor tree with three modules: one with
# a LICENSE and a NOTICE, one with LICENSE.txt and PATENTS, and one listed
# without packages (not vendored, so not shipped).
mkdir -p "$tmp/goroot" "$tmp/v1/example.com/a" "$tmp/v1/example.com/b/v2/sub"
printf 'go1.99.1\ntime 2026-01-01\n' >"$tmp/goroot/VERSION"
echo 'GO-LICENSE-TEXT' >"$tmp/goroot/LICENSE"
echo 'GO-PATENTS-TEXT' >"$tmp/goroot/PATENTS"
echo 'A-LICENSE-TEXT' >"$tmp/v1/example.com/a/LICENSE"
echo 'A-NOTICE-TEXT' >"$tmp/v1/example.com/a/NOTICE"
echo 'not a license' >"$tmp/v1/example.com/a/a.go"
echo 'B-LICENSE-TEXT' >"$tmp/v1/example.com/b/v2/LICENSE.txt"
echo 'B-PATENTS-TEXT' >"$tmp/v1/example.com/b/v2/PATENTS"
# A package directory inside a module with its own license (copied code
# with another copyright holder), and a source file named like a license.
mkdir -p "$tmp/v1/example.com/a/internal/copied"
echo 'A-NESTED-LICENSE-TEXT' >"$tmp/v1/example.com/a/internal/copied/LICENSE"
echo 'package a // LICENSE-GO-SOURCE' >"$tmp/v1/example.com/a/license.go"
# Module example.com/c contains the root of another module, example.com/c/v3:
# each license belongs to its own module only.
mkdir -p "$tmp/v1/example.com/c/v3"
echo 'C-LICENSE-TEXT' >"$tmp/v1/example.com/c/LICENSE"
echo 'C3-LICENSE-TEXT' >"$tmp/v1/example.com/c/v3/LICENSE"
cat >"$tmp/v1/modules.txt" <<'EOF'
# example.com/a v1.2.3
## explicit; go 1.22
example.com/a
# example.com/b/v2 v2.0.0 => example.com/fork/b/v2 v2.0.1
## explicit; go 1.22
example.com/b/v2/sub
# example.com/c v1.0.0
## explicit; go 1.22
example.com/c
# example.com/c/v3 v3.0.0
## explicit; go 1.22
example.com/c/v3
# example.com/unused v0.1.0
## explicit; go 1.22
EOF

if ! sh "$script" "$tmp/v1" "$tmp/goroot" >"$tmp/out1" 2>"$tmp/err1"; then
	bad "complete tree rejected: $(cat "$tmp/err1")"
fi
for want in 'Go standard library go1.99.1' GO-LICENSE-TEXT GO-PATENTS-TEXT \
	'example.com/a v1.2.3' A-LICENSE-TEXT A-NOTICE-TEXT \
	'example.com/b/v2 v2.0.0 => example.com/fork/b/v2 v2.0.1' B-LICENSE-TEXT B-PATENTS-TEXT; do
	grep -qF "$want" "$tmp/out1" || bad "output lacks: $want"
done
grep -qF 'not a license' "$tmp/out1" && bad "output includes a source file"
grep -qF 'LICENSE-GO-SOURCE' "$tmp/out1" && bad "output includes a source file named like a license"
grep -qF -- '--- example.com/a/internal/copied/LICENSE ---' "$tmp/out1" ||
	bad "output lacks a license nested in a package directory"
grep -qF 'A-NESTED-LICENSE-TEXT' "$tmp/out1" || bad "output lacks the nested license text"
[ "$(grep -c 'C3-LICENSE-TEXT' "$tmp/out1")" = 1 ] || bad "a nested module's license is not listed exactly once"
grep -qF -- '--- example.com/c/v3/LICENSE ---' "$tmp/out1" || bad "a nested module's license lacks its heading"
grep -qF -- '--- example.com/c/LICENSE ---' "$tmp/out1" || bad "the outer module's license lacks its heading"
grep -qF 'example.com/unused' "$tmp/out1" && bad "output includes a module without packages"
# Each file's text follows its heading.
awk '/^--- example.com\/a\/NOTICE ---$/ { want = 1; next }
	want && NF { if ($0 == "A-NOTICE-TEXT") ok = 1; want = 0 }
	END { exit !ok }' "$tmp/out1" ||
	bad "NOTICE text does not follow its heading"

# A vendored module without any license file fails, naming the module.
mkdir -p "$tmp/v2/example.com/nolicense"
echo 'package x' >"$tmp/v2/example.com/nolicense/x.go"
printf '# example.com/nolicense v1.0.0\n## explicit\nexample.com/nolicense\n' >"$tmp/v2/modules.txt"
if sh "$script" "$tmp/v2" "$tmp/goroot" >/dev/null 2>"$tmp/err2"; then
	bad "module without a license accepted"
fi
grep -qF example.com/nolicense "$tmp/err2" || bad "error does not name the module: $(cat "$tmp/err2")"

# A module whose only license belongs to copied code in a package
# directory has no license of its own and fails.
mkdir -p "$tmp/v4/example.com/onlynested/internal/copied"
echo 'NESTED' >"$tmp/v4/example.com/onlynested/internal/copied/LICENSE"
printf '# example.com/onlynested v1.0.0\n## explicit\nexample.com/onlynested\n' >"$tmp/v4/modules.txt"
if sh "$script" "$tmp/v4" "$tmp/goroot" >/dev/null 2>&1; then
	bad "module with only a nested license accepted"
fi

# A source file named like a license does not count as one.
mkdir -p "$tmp/v3/example.com/onlysource"
echo 'package x' >"$tmp/v3/example.com/onlysource/license.go"
printf '# example.com/onlysource v1.0.0\n## explicit\nexample.com/onlysource\n' >"$tmp/v3/modules.txt"
if sh "$script" "$tmp/v3" "$tmp/goroot" >/dev/null 2>&1; then
	bad "license.go accepted as a license file"
fi

# A Go root without a license fails.
mkdir "$tmp/emptygoroot"
if sh "$script" "$tmp/v1" "$tmp/emptygoroot" >/dev/null 2>&1; then
	bad "Go root without a license accepted"
fi

# A missing modules.txt fails.
if sh "$script" "$tmp/missing" "$tmp/goroot" >/dev/null 2>&1; then
	bad "missing vendor directory accepted"
fi

# The real vendor tree passes.
if ! sh "$script" vendor "$(go env GOROOT)" >"$tmp/real" 2>"$tmp/errreal"; then
	bad "vendor/ rejected: $(cat "$tmp/errreal")"
fi

[ "$fail" = 0 ] && echo "licenses: all checks passed"
exit "$fail"
