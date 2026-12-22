#!/bin/sh
# Lists the jobs of one workflow run attempt that GitHub cancelled because
# no hosted runner picked them up: no-runner-jobs.sh <run-id> <attempt>
# Prints one job name per line, nothing when there is none. Jobs cancelled
# for any other reason (a newer push, a person) are left out. Needs gh with
# GH_REPO set, or run inside a clone; reads jobs (actions: read) and their
# check-run annotations (checks: read).
set -eu

[ $# -eq 2 ] || { echo "usage: $0 <run-id> <attempt>" >&2; exit 2; }
run=$1 attempt=$2
tab=$(printf '\t')

# Each gh call runs on its own, not as the left side of a pipe, so an API
# error fails the script instead of looking like "no such job".
cancelled=$(gh api --paginate "repos/{owner}/{repo}/actions/runs/$run/attempts/$attempt/jobs" \
	--jq '.jobs[] | select(.conclusion == "cancelled") | "\(.id)\t\(.name)"')
[ -n "$cancelled" ] || exit 0
printf '%s\n' "$cancelled" | while IFS=$tab read -r id name; do
	messages=$(gh api "repos/{owner}/{repo}/check-runs/$id/annotations" --jq '.[].message')
	case $messages in
	*'was not acquired by Runner'*) printf '%s\n' "$name" ;;
	esac
done
