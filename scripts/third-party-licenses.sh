#!/bin/sh
# Print the license texts of the third-party code built into keyhole:
# third-party-licenses.sh <vendor-dir> <goroot> > THIRD_PARTY_LICENSES
# Covers the Go standard library (LICENSE and PATENTS from <goroot>) and
# every module in <vendor-dir>/modules.txt that has vendored packages, with
# each license, copyright, notice and patents file `go mod vendor` copied
# into the module's directory, at its root or in a package directory (code
# copied from elsewhere with its own license), but not inside the directory
# of another vendored module. Fails, naming the module, when a module has
# no license file at its root (one in a package directory covers only the
# code copied there) or the Go root has none, so a new dependency cannot
# ship without one.
set -eu

[ $# -eq 2 ] || { echo "usage: $0 <vendor-dir> <goroot>" >&2; exit 2; }
vendor=$1 goroot=$2

[ -f "$vendor/modules.txt" ] || { echo "third-party-licenses: $vendor/modules.txt not found" >&2; exit 1; }

rule='================================================================'

# license_files [-root] <dir> [<skip>...]: list the license-like files in
# <dir> (only directly in it with -root), as paths relative to <dir>,
# leaving out files under the relative directories <skip>. A name counts
# when it starts with one of the words `go mod vendor` keeps and is not a
# source file, so license.go does not.
license_files() {
	depth=
	if [ "$1" = -root ]; then depth='-maxdepth 1'; shift; fi
	dir=$1; shift
	# shellcheck disable=SC2086 # $depth is empty or two words
	(cd "$dir" && find . $depth -type f) | sed 's|^\./||' | awk -v skip="$*" '
		BEGIN { n = split(skip, sk, " ") }
		{
			for (i = 1; i <= n; i++) if (index($0, sk[i] "/") == 1) next
			b = tolower($0); sub(/.*\//, "", b)
			if (b !~ /^(copying|copyleft|copyright|legal|licen[cs]e|notice|patents)([-._][a-z0-9-]+)*$/) next
			if (b ~ /\.(go|s|c|h|cc|cpp|m|py|js|ts|sh|json|ya?ml|mod|sum)$/) next
			print
		}' | sort
}

# section <heading> <dir> <label> <files>: print each of the newline-
# separated <files> (relative to <dir>) under <heading>, each headed with
# <label>/<file>. Fails unless <dir> itself holds a license file: one in a
# package directory covers only the code copied there.
section() {
	files=$4
	if ! printf '%s\n' "$files" | grep -v / | grep -qiE '^(copying|copyleft|copyright|licen[cs]e)'; then
		echo "third-party-licenses: no license file for $1 in $2" >&2
		return 1
	fi
	printf '%s\n%s\n%s\n' "$rule" "$1" "$rule"
	printf '%s\n' "$files" | while IFS= read -r f; do
		printf '\n--- %s/%s ---\n\n' "$3" "$f"
		cat "$2/$f"
	done
	printf '\n'
}

cat <<'EOF'
keyhole is licensed under the Apache License 2.0 (see LICENSE). The keyhole
binary also contains the following third-party software, distributed under
the licenses below.

EOF

gover=$(sed -n 1p "$goroot/VERSION" 2>/dev/null || true)
section "Go standard library ${gover:-(unknown version)}" "$goroot" go "$(license_files -root "$goroot")"

# Module header lines ("# path version [=> replacement version]") of the
# modules that have at least one vendored package, tab-separated from the
# module path.
modules=$(awk '
	/^# / { hdr = substr($0, 3); path = $2; listed = 0; next }
	/^#/ { next }
	NF && hdr != "" && !listed { print path "\t" hdr; listed = 1 }
' "$vendor/modules.txt")

status=0
tab=$(printf '\t')
paths=$(printf '%s\n' "$modules" | cut -f1)
while IFS="$tab" read -r path hdr; do
	[ -n "$path" ] || continue
	# The directories of other vendored modules inside this one, such as
	# example.com/m/v2 inside example.com/m, belong to those modules.
	skip=$(printf '%s\n' "$paths" | awk -v p="$path/" 'index($0, p) == 1 { print substr($0, length(p) + 1) }')
	# shellcheck disable=SC2086 # module paths contain no spaces
	files=$(license_files "$vendor/$path" $skip)
	section "$hdr" "$vendor/$path" "$path" "$files" || status=1
done <<EOF
$modules
EOF
exit "$status"
