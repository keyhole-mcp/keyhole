#!/bin/sh
# Re-runs a finished CI or Release run while GitHub cancels its jobs because
# no hosted runner picked them up (ADR 0028). Run by rerun-no-runner.yml.
# Reads RUN, ATTEMPT (the attempt that just finished), WORKFLOW (CI or
# Release), EVENT, BRANCH and SHA from the triggering run, and GH_REPO.
# Waits for each re-run here instead of relying on its completion to start
# this workflow again, since a re-run started with GITHUB_TOKEN may not fire
# workflow_run. Exits non-zero, so the run shows red and notifies, when it
# gives up or when a re-run on main passes but no Release run follows.
set -eu

: "${RUN:?}" "${ATTEMPT:?}" "${WORKFLOW:?}" "${EVENT:?}" "${BRANCH:?}" "${SHA:?}" "${GH_REPO:?}"
MAX_ATTEMPT=${MAX_ATTEMPT:-4}
POLL=${POLL:-30}
# Polls per attempt: 100 minutes at the default interval, so three attempts
# and the Release check fit in the workflow's 350-minute job timeout.
POLLS=${POLLS:-200}
dir=$(dirname "$0")

run_field() { gh api "repos/$GH_REPO/actions/runs/$RUN" --jq "$1"; }

# Another instance, or a person, may already have re-run this run.
latest=$(run_field .run_attempt)
if [ "$latest" != "$ATTEMPT" ]; then
	echo "run $RUN is at attempt $latest, not $ATTEMPT; nothing to do"
	exit 0
fi

attempt=$ATTEMPT reran=0
while :; do
	jobs=$(sh "$dir/unsuccessful-jobs.sh" "$RUN" "$attempt")
	[ -z "$jobs" ] || printf 'attempt %s:\n%s\n' "$attempt" "$jobs"
	decision=$(printf '%s\n' "$jobs" | sh "$dir/rerun-decision.sh")
	case $decision in
	rerun) ;;
	*)
		echo "attempt $attempt: $decision"
		[ "$reran" -eq 1 ] || exit 0
		break
		;;
	esac
	if [ "$attempt" -ge "$MAX_ATTEMPT" ]; then
		echo "::error::run $RUN still has jobs without a runner after attempt $attempt; re-run it by hand: gh run rerun $RUN --failed"
		exit 1
	fi
	# A pull request's CI runs share a concurrency group that cancels older
	# runs, so re-running a run for an older commit would cancel the run for
	# the newer one.
	if [ "$EVENT" = pull_request ]; then
		head=$(gh api "repos/$GH_REPO/branches/$BRANCH" --jq .commit.sha 2>/dev/null) || head=
		if [ "$head" != "$SHA" ]; then
			echo "the branch has moved on from $SHA; not re-running"
			exit 0
		fi
	fi
	gh run rerun "$RUN" --failed
	reran=1
	next=$((attempt + 1))
	echo "re-ran the failed jobs of run $RUN; waiting for attempt $next"
	i=0
	while :; do
		state=$(run_field '"\(.run_attempt) \(.status)"')
		[ "$state" != "$next completed" ] || break
		if [ "${state%% *}" -gt "$next" ]; then
			echo "someone else re-ran run $RUN (now attempt ${state%% *}); leaving it to them"
			exit 0
		fi
		i=$((i + 1))
		if [ "$i" -gt "$POLLS" ]; then
			echo "::error::attempt $next of run $RUN did not finish in time"
			exit 1
		fi
		sleep "$POLL"
	done
	attempt=$next
	conclusion=$(run_field .conclusion)
	echo "attempt $attempt: $conclusion"
	[ "$conclusion" != success ] || break
done

# A CI run on main that passed only after a re-run should still start a
# release. If no Release run follows, say so instead of leaving main
# unreleased.
if [ "$WORKFLOW" = CI ] && [ "$EVENT" = push ] && [ "$BRANCH" = main ] && [ "$(run_field .conclusion)" = success ]; then
	# The failed first attempt already started a Release run, which skipped
	# its jobs; only one started after the last attempt counts. A Release
	# run carries main's tip when it starts, not $SHA, and a newer commit's
	# release includes $SHA, so any Release run started since counts.
	since=$(run_field .run_started_at)
	i=0
	while [ "$i" -lt 20 ]; do
		found=$(gh api "repos/$GH_REPO/actions/workflows/release.yml/runs?per_page=20" \
			--jq "[.workflow_runs[] | select(.created_at >= \"$since\")] | length")
		if [ "$found" -gt 0 ]; then
			echo "a Release run started after attempt $attempt of run $RUN"
			exit 0
		fi
		i=$((i + 1))
		sleep "$POLL"
	done
	echo "::error::CI for $SHA on main passed after a re-run, but no Release run started; the next CI run on main releases it, or start one by re-running CI run $RUN by hand"
	exit 1
fi
