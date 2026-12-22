#!/bin/sh
# Tests scripts/rerun-no-runner.sh (with unsuccessful-jobs.sh and
# rerun-decision.sh) against a stub gh that answers from files. Needs jq.
set -u
cd "$(dirname "$0")/.." || exit 1
root=$(mktemp -d)
trap 'rm -rf "$root"' EXIT
fail=0
bad() { echo "FAIL: $*"; fail=1; }

# The stub: the run's current attempt is in $STATE/attempt; the jobs of
# attempt N in $STATE/jobs.N and its conclusion in $STATE/concl.N; check run
# ids from 9000 carry the "not acquired" annotation. `gh run rerun` adds an
# attempt and is logged in $STATE/reruns; the next attempt's files must exist.
mkdir "$root/bin"
cat >"$root/bin/gh" <<'STUB'
#!/bin/sh
set -eu
S=$STATE
if [ "$1" = run ] && [ "$2" = rerun ]; then
	echo "$3 $4" >>"$S/reruns"
	echo $(( $(cat "$S/attempt") + ${STEP:-1} )) >"$S/attempt"
	exit 0
fi
[ "$1" = api ] || { echo "stub: unexpected gh $*" >&2; exit 9; }
shift
[ "$1" != --paginate ] || shift
path=$1 jq=.
[ "${2:-}" != --jq ] || jq=$3
a=$(cat "$S/attempt")
case $path in
*/actions/runs/*/attempts/*/jobs) n=${path%/jobs}; n=${n##*/}; json=$(cat "$S/jobs.$n") ;;
*/actions/runs/*) json="{\"run_attempt\":$a,\"status\":\"completed\",\"conclusion\":\"$(cat "$S/concl.$a")\",\"run_started_at\":\"2026-12-22T10:0$a:00Z\"}" ;;
*/check-runs/9*/annotations) json='[{"message":"The job was not acquired by Runner of type hosted even after multiple attempts"}]' ;;
*/check-runs/*/annotations) json='[{"message":"Canceling since a higher priority waiting request exists"}]' ;;
*/branches/*) [ -f "$S/branch_head" ] || { echo "gh: Not Found (HTTP 404)" >&2; exit 1; }; json="{\"commit\":{\"sha\":\"$(cat "$S/branch_head")\"}}" ;;
*/workflows/release.yml/runs*) json=$(cat "$S/release_runs") ;;
*) echo "stub: unexpected path $path" >&2; exit 9 ;;
esac
printf '%s\n' "$json" | jq -r "$jq"
STUB
chmod +x "$root/bin/gh"

no_runner='{"jobs":[{"id":1,"conclusion":"success","name":"changes"},{"id":9001,"conclusion":"cancelled","name":"test (macos-latest)"},{"id":2,"conclusion":"failure","name":"ci-ok"}]}'
all_ok='{"jobs":[{"id":1,"conclusion":"success","name":"changes"},{"id":3,"conclusion":"success","name":"test (macos-latest)"},{"id":4,"conclusion":"success","name":"ci-ok"}]}'
test_failed='{"jobs":[{"id":1,"conclusion":"failure","name":"test (ubuntu-latest)"},{"id":9002,"conclusion":"cancelled","name":"test (macos-latest)"},{"id":2,"conclusion":"failure","name":"ci-ok"}]}'
# The real failure is the last job listed.
failed_last='{"jobs":[{"id":9003,"conclusion":"cancelled","name":"test (macos-latest)"},{"id":5,"conclusion":"failure","name":"test (ubuntu-latest)"}]}'
# A Release run: one darwin build leg without a runner, publish skipped.
release_leg='{"jobs":[{"id":6,"conclusion":"success","name":"release"},{"id":9004,"conclusion":"cancelled","name":"build (macos-latest, darwin, arm64)"},{"id":7,"conclusion":"skipped","name":"publish"}]}'
release_before='{"workflow_runs":[{"created_at":"2026-12-22T09:59:00Z"}]}'
release_after='{"workflow_runs":[{"created_at":"2026-12-22T09:59:00Z"},{"created_at":"2026-12-22T10:02:30Z"}]}'

# scenario <name>: a fresh state directory, current attempt 1
scenario() {
	STATE=$root/$1
	mkdir "$STATE"
	echo 1 >"$STATE/attempt"
	: >"$STATE/reruns"
	echo "$release_after" >"$STATE/release_runs"
	export STATE
}
# attempt <n> <jobs> <conclusion>
attempt() { echo "$2" >"$STATE/jobs.$1"; echo "$3" >"$STATE/concl.$1"; }
# run [VAR=value...]: run the script for attempt 1 of a CI push to main
run() {
	env PATH="$root/bin:$PATH" GH_REPO=o/r RUN=7 ATTEMPT=1 WORKFLOW=CI EVENT=push BRANCH=main SHA=abc \
		POLL=0 POLLS=3 "$@" sh scripts/rerun-no-runner.sh >"$STATE/log" 2>&1
}
reruns() { grep -c . "$STATE/reruns"; }

scenario recovers
attempt 1 "$no_runner" failure
attempt 2 "$all_ok" success
run || bad "recovers: exit $?: $(cat "$STATE/log")"
[ "$(reruns)" = 1 ] || bad "recovers: $(reruns) re-runs, want 1"
grep -q -- '7 --failed' "$STATE/reruns" || bad "recovers: did not re-run with --failed"

scenario gives-up
attempt 1 "$no_runner" failure
attempt 2 "$no_runner" failure
attempt 3 "$no_runner" failure
attempt 4 "$no_runner" failure
if run; then bad "gives-up: exited 0 after the last attempt"; fi
[ "$(reruns)" = 3 ] || bad "gives-up: $(reruns) re-runs, want 3"
grep -q 're-run it by hand' "$STATE/log" || bad "gives-up: no hint to re-run by hand: $(cat "$STATE/log")"

scenario real-failure
attempt 1 "$test_failed" failure
run || bad "real-failure: exit $?"
[ "$(reruns)" = 0 ] || bad "real-failure: re-ran a run with a failed test"

scenario failed-last
attempt 1 "$failed_last" failure
run || bad "failed-last: exit $?"
[ "$(reruns)" = 0 ] || bad "failed-last: re-ran a run whose last job really failed"

scenario release-one-leg
attempt 1 "$release_leg" failure
attempt 2 "$all_ok" success
run WORKFLOW=Release || bad "release-one-leg: exit $?: $(cat "$STATE/log")"
[ "$(reruns)" = 1 ] || bad "release-one-leg: $(reruns) re-runs, want 1"

scenario already-rerun
attempt 1 "$no_runner" failure
attempt 2 "$no_runner" failure
echo 2 >"$STATE/attempt"
run || bad "already-rerun: exit $?"
[ "$(reruns)" = 0 ] || bad "already-rerun: re-ran a run that is past the attempt"

scenario pr-moved
attempt 1 "$no_runner" failure
echo def >"$STATE/branch_head"
run EVENT=pull_request BRANCH=feat/x || bad "pr-moved: exit $?"
[ "$(reruns)" = 0 ] || bad "pr-moved: re-ran a pull request run for an older commit"

scenario pr-current
attempt 1 "$no_runner" failure
attempt 2 "$all_ok" success
echo abc >"$STATE/branch_head"
run EVENT=pull_request BRANCH=feat/x || bad "pr-current: exit $?: $(cat "$STATE/log")"
[ "$(reruns)" = 1 ] || bad "pr-current: $(reruns) re-runs, want 1"

scenario no-release
attempt 1 "$no_runner" failure
attempt 2 "$all_ok" success
echo "$release_before" >"$STATE/release_runs"
if run; then bad "no-release: exited 0 though no Release run followed the re-run"; fi
grep -q 'no Release run started' "$STATE/log" || bad "no-release: no error: $(cat "$STATE/log")"

scenario release-workflow
attempt 1 "$no_runner" failure
attempt 2 "$all_ok" success
echo "$release_before" >"$STATE/release_runs"
run WORKFLOW=Release || bad "release-workflow: a re-run Release run looked for a Release run: $(cat "$STATE/log")"

# Someone else re-runs the run while the job waits: the stub's re-run
# lands two attempts on.
scenario overtaken
attempt 1 "$no_runner" failure
attempt 3 "$no_runner" failure
run STEP=2 || bad "overtaken: exit $?: $(cat "$STATE/log")"
grep -q 'someone else' "$STATE/log" || bad "overtaken: did not stop for the newer attempt: $(cat "$STATE/log")"

scenario never-finishes
attempt 1 "$no_runner" failure
attempt 2 "$all_ok" success
sed -i.bak 's/"status\\":\\"completed/"status\\":\\"in_progress/' "$root/bin/gh" 2>/dev/null
if run; then bad "never-finishes: exited 0 while the attempt never finished"; fi
mv "$root/bin/gh.bak" "$root/bin/gh" 2>/dev/null

[ "$fail" -eq 0 ] && echo "rerun-no-runner tests passed"
exit "$fail"
