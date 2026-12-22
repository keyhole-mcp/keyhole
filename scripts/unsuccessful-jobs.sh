#!/bin/sh
# Lists the jobs of one workflow run attempt that neither succeeded nor were
# skipped: unsuccessful-jobs.sh <run-id> <attempt>
# One line per job, "<reason><TAB><name>": reason is no-runner when GitHub
# cancelled the job because no hosted runner picked it up (by its
# annotation), and other for any other failure or cancellation. Prints
# nothing when every job succeeded or was skipped. Needs gh with GH_REPO set,
# or run inside a clone; reads jobs (actions: read) and their check-run
# annotations (checks: read).
set -eu

[ $# -eq 2 ] || { echo "usage: $0 <run-id> <attempt>" >&2; exit 2; }
run=$1 attempt=$2
tab=$(printf '\t')

# Each gh call runs on its own, not as the left side of a pipe, so an API
# error fails the script instead of looking like "no such job".
jobs=$(gh api --paginate "repos/{owner}/{repo}/actions/runs/$run/attempts/$attempt/jobs" \
	--jq '.jobs[] | select(.conclusion != "success" and .conclusion != "skipped") | "\(.id)\t\(.conclusion)\t\(.name)"')
[ -n "$jobs" ] || exit 0
printf '%s\n' "$jobs" | while IFS=$tab read -r id conclusion name; do
	reason=other
	if [ "$conclusion" = cancelled ]; then
		messages=$(gh api "repos/{owner}/{repo}/check-runs/$id/annotations" --jq '.[].message')
		case $messages in
		*'was not acquired by Runner'*) reason=no-runner ;;
		esac
	fi
	printf '%s\t%s\n' "$reason" "$name"
done
