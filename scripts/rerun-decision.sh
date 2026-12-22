#!/bin/sh
# Decides whether a run attempt should be re-run, from unsuccessful-jobs.sh
# output on stdin. Prints "rerun" when at least one job was cancelled because
# no runner picked it up and every other unsuccessful job is ci-ok, which
# fails only because of them. Otherwise prints "stop: <why>". Exits 2 on a
# line it cannot read.
set -eu
tab=$(printf '\t')
no_runner=0 others=
# A last line without a newline still counts; blank lines are skipped.
while IFS=$tab read -r reason name || [ -n "$reason" ]; do
	case $reason in
	'') ;;
	no-runner) no_runner=$((no_runner + 1)) ;;
	other) [ "$name" = ci-ok ] || others="$others${others:+, }$name" ;;
	*) echo "unreadable job line: $reason" >&2; exit 2 ;;
	esac
done
if [ -n "$others" ]; then
	echo "stop: failed or cancelled for another reason: $others"
elif [ "$no_runner" -eq 0 ]; then
	echo "stop: no job was cancelled for lack of a runner"
else
	echo "rerun"
fi
