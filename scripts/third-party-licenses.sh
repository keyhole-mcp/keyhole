#!/bin/sh
# Print the license texts of the third-party code built into keyhole:
# third-party-licenses.sh <vendor-dir> <goroot> > THIRD_PARTY_LICENSES
# Covers the Go standard library (LICENSE and PATENTS from <goroot>) and
# every module in <vendor-dir>/modules.txt that has vendored packages, with
# each license, notice and patents file `go mod vendor` copied from the
# module root. Fails, naming the module, when a module or the Go root has
# no license file, so a new dependency cannot ship without one.
set -eu

[ $# -eq 2 ] || { echo "usage: $0 <vendor-dir> <goroot>" >&2; exit 2; }
vendor=$1 goroot=$2

[ -f "$vendor/modules.txt" ] || { echo "third-party-licenses: $vendor/modules.txt not found" >&2; exit 1; }

rule='================================================================'

# section <heading> <dir> <label>: print every license-like file directly
# in <dir> under <heading>, each headed with <label>/<file name>.
section() {
	files=$(find "$2" -maxdepth 1 -type f | sed 's|.*/||' |
		grep -iE '^(copying|copyleft|copyright|legal|licen[cs]e|notice|patents)' | sort || true)
	if ! printf '%s\n' "$files" | grep -qiE '^(copying|copyleft|copyright|licen[cs]e)'; then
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
section "Go standard library ${gover:-(unknown version)}" "$goroot" go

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
while IFS="$tab" read -r path hdr; do
	[ -n "$path" ] || continue
	section "$hdr" "$vendor/$path" "$path" || status=1
done <<EOF
$modules
EOF
exit "$status"
