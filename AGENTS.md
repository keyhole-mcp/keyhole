# AGENTS.md

## Project overview

keyhole is a Go MCP proxy daemon with a client CLI in the same binary. It resolves `${scheme:ref}` secret references from password managers (1Password, OS keyring) after a GUI approval, runs or proxies MCP servers, and exposes per-project profiles as local Streamable HTTP endpoints.
Module: `github.com/keyhole-mcp/keyhole`. Platforms: linux and darwin (amd64, arm64) only.
Design rationale lives in [documentation/adr/](documentation/adr/README.md); current architecture in [documentation/architecture.md](documentation/architecture.md).

## Setup

Run `make setup` first. It enables the git hooks in `.githooks/`. Requires Go (see `go.mod`).

## Worktrees

Agents never change files, switch branches, build, test, commit or push in the main clone (the directory the repository was cloned into). It is the operator's domain: the operator may check out any branch or leave uncommitted work there, so never assume it is on `main` or matches `origin/main`. Agents use it only for read-only commands and to manage worktrees and their local branches; to read `main`, use a worktree or `git show origin/main:<path>`.

- Each task gets its own worktree on its own branch, created from an up-to-date `origin/main`. Run this from the main clone, never from inside another worktree, or the new worktree ends up nested in it: `git fetch origin && git worktree add .claude/worktrees/<name> -b <type>/<topic> origin/main`. In Claude Code, `EnterWorktree` and subagents with `isolation: "worktree"` also create worktrees under `.claude/worktrees/`, but they may start from a stale `origin/main` and name the branch `worktree-<name>`: run `git fetch origin && git rebase origin/main` in the new worktree right away, and rename the branch with `git branch -m <type>/<topic>` before the first push.
- Push a task branch the first time with `git push -u origin HEAD`. A bare `git push` could follow an upstream inherited from `origin/main` and push to `main`.
- Everything for the task happens inside the worktree: edits, `make` targets, tests, commits and pushes. The git hooks apply there too, because `make setup` stores `core.hooksPath` in the shared repository config.
- Tools in the main clone never pick up a worktree: Go's `./...` and `make lint` skip directories whose names start with a dot, and `make fmt` lists files with `git ls-files`, which does not look inside a directory that has its own `.git`.
- Branches older than the `.gitignore` entry for `.claude/worktrees/` show it as untracked in the main clone, and `git add -A` there would commit the worktrees as embedded repositories. Agents never stage in the main clone; operators who work on such branches can add `/.claude/worktrees/` to `.git/info/exclude`, which applies whatever branch is checked out.
- Give subagents, including the reviewer, the worktree's absolute path, and have them run their commands there.
- Whenever an agent creates a worktree, it first cleans up the others under `.claude/worktrees/`. Run `git fetch origin` and `git worktree prune`, then check each worktree in `git worktree list --porcelain`. Remove one only if all of these hold:
  - It is not the agent's own worktree, it is not marked `locked`, and it has a branch (a detached HEAD is reported, not removed).
  - Its branch is merged: a merged pull request has that branch as its head and the branch tip as its head commit (`gh pr list --head <branch> --state merged --json headRefOid` lists `git rev-parse <branch>`). This covers merge, squash and rebase merges. A branch without such a pull request counts as not merged, including a new branch with no commits yet, a branch with commits added after its merge, and any `gh` error.
  - `git -C <worktree> status --porcelain --ignored` lists nothing except build outputs (`bin/`, `dist/`, `*.test`, `*.out`). `git worktree remove` also deletes ignored files such as `.env`, so those count as changes.

  Then run `git worktree remove .claude/worktrees/<name>` and `git branch -D <branch>`. Use `-D` because `-d` checks the branch's upstream, or the main clone's HEAD when there is none, never `origin/main`; the merged pull request is the proof. Leave every other worktree alone: another session may be using it. Report a merged worktree that still has changes instead of removing it. Agents do not delete remote branches. Abandoned work is removed only when the operator says so, and `--force` is never used to discard changes unless the operator asks.

## Layout

```
cmd/keyhole/        cobra root command; one file per subcommand
internal/version/   build version (ldflags)
internal/paths/     platform config/state/runtime directories
internal/config/    daemon TOML config (defaults, validation)
internal/subst/     ${scheme:ref} secret reference parsing and expansion
internal/secrets/   secret Value (redacted), provider registry, TTL-cached Resolver, test Fake
internal/secrets/onepassword/  1Password provider (op, op-env) over the official SDK
internal/secrets/keyring/  OS keyring provider (keyring scheme, service "keyhole")
internal/spec/      keyhole.json model, validation, hashing, env assembly (Resolve)
internal/approval/  in-memory GUI approval gate, executable pinning, CLI queue
internal/events/    security event list (merged, acknowledgeable), rate-limited notifications and log lines
internal/notify/    desktop notifications: freedesktop D-Bus on Linux, osascript on macOS
internal/harden/    daemon self-hardening: non-dumpable/deny attach, no core dumps
internal/service/   systemd user unit and launchd agent install/uninstall/status
internal/upstream/  MCP client connections to backends (stdio process, Streamable HTTP with injected headers)
internal/backend/   backend manager: lazy start, per-profile isolation, sharing, idle stop, crash restart
internal/proxy/     per-(profile, server) MCP server: mirroring, forwarding, elicitation translation, progress
internal/builtin/   built-in "keyhole" MCP server per profile: bootstrap, status and validate tools (read-only, no secrets)
internal/dataplane/ local Streamable HTTP data plane: routing, bearer token, Host/Origin checks, stateless/stateful routing
internal/profile/   profile store (specs with refs, endpoint token, lifecycle), ids, diff, prune
internal/control/   control API over the Unix socket (peer-UID check), its types and Go client
internal/daemon/    daemon.Run: wires everything, apply/remove/prune, lifecycle, sd_notify
internal/harness/   harness emitter interface, registry, gitignore helper
internal/harness/claudecode/  Claude Code .mcp.json emitter
internal/harness/codex/  Codex .codex/config.toml emitter
internal/harness/cursor/  Cursor .cursor/mcp.json emitter
internal/testserver/  MCP test server (main) and its constructor (server/), built by tests
internal/testutil/  shared test helpers (BuildTestServer, Main, ShortTempDir)
test/e2e/           end-to-end tests (build tag integration): real daemon + CLI + test server
documentation/      architecture.md and adr/
vendor/             vendored Go dependencies (generated, never hand-edited)
release/            semantic-release config and lockfile-pinned Node tooling (release workflow only)
packaging/          nfpm.yaml: .deb and .rpm package description (ADR 0023)
scripts/            test-hooks.sh, build-release.sh (release build + package), check-packages.sh, third-party-licenses.sh (THIRD_PARTY_LICENSES from vendor/), test-licenses.sh, check-archive.sh (checks a release archive), test-check-archive.sh, rerun-no-runner.sh with unsuccessful-jobs.sh and rerun-decision.sh (re-runs jobs GitHub cancelled for lack of a runner), test-rerun-decision.sh, test-rerun-no-runner.sh
.githooks/          commit-msg, pre-commit (POSIX sh)
.github/            dependabot.yml, dependency-review-config.yml (vulnerability and license allowlist)
.github/workflows/  ci.yml, release.yml, vulncheck.yml, fuzz.yml, dependency-review.yml, scorecard.yml, rerun-no-runner.yml
.claude/agents/     reviewer.md: Claude Code read-only reviewer subagent (see Review process)
.claude/worktrees/  agent worktrees, one per task (gitignored; see Worktrees)
```

Update this section whenever a package or directory is added or removed.

## Make targets

- `make setup`: enable git hooks.
- `make build`: build `bin/keyhole` (version injected via ldflags; `VERSION=x` overrides `dev`).
- `make test`: `go test -race ./...`.
- `make test-integration`: tests with build tag `integration` (includes `test/e2e`).
- `make vet`: `go vet ./...`, then again with `-tags integration,manual`, so the tagged files are vetted too. CI runs it on both OSes.
- `make fuzz`: fuzz `FuzzExpand` and `FuzzExpandPieces` (`internal/subst`) for `FUZZTIME` each (default `60s`); `go test` alone runs only their seed inputs. `fuzz.yml` runs it every three days. A failing input lands in `internal/subst/testdata/fuzz/<target>/`: commit it with the fix, so `go test` keeps checking it. A new fuzz target goes into `FUZZ_TARGETS` in the Makefile.
- `make lint`: golangci-lint, pinned by `GOLANGCI_LINT_VERSION` in the Makefile (keep `.github/workflows/ci.yml` in sync), installed into `bin/` and run four times: with `GOOS=linux` and `GOOS=darwin`, so the other OS's files (`*_linux.go`, `*_darwin.go`, `//go:build linux` or `darwin` lines) are linted on any host, each once without build tags and once with `--build-tags integration,manual`, which adds the tagged test files (and drops the few `!integration` ones). CI's Linux leg runs the same four. The linters are set in `.golangci.yml`; `gosec` skips test code and the test helpers. A finding that is not a real problem gets a `//nolint:<linter> // <rule>: <reason>` on its line; `nolintlint` rejects a directive without a linter or a reason.
- `make vendor`: `go mod tidy && go mod vendor`.
- `make vulncheck`: govulncheck for the Linux and the macOS build, pinned by `GOVULNCHECK_VERSION` in the Makefile.
- `make fmt`: gofmt the tree (excluding `vendor/`).
- `make hooks-test`: test the commit-msg hook.
- `make licenses-test`: test `scripts/third-party-licenses.sh`.
- `make archive-test`: test `scripts/check-archive.sh`.
- `make rerun-test`: test `scripts/rerun-decision.sh` and `scripts/rerun-no-runner.sh` (needs `jq`).
- `make release-snapshot`: build and package a host-platform release archive (`scripts/build-release.sh`); on Linux also the `.deb` and `.rpm`.
- `make packages-test`: Linux only. Build the snapshot `.deb` and `.rpm` for the host architecture and check them with `scripts/check-packages.sh` (needs `objdump`, `rpm`, `rpm2cpio`, `cpio`, and `dpkg-deb` or `ar`).

## Testing rules

- TDD: write the failing test first, watch it fail, then implement.
- `go test -short ./...` runs in pre-commit and must stay under about 20 s.
- Build tag `integration`: slower tests that spawn processes or sockets; run in CI.
- The `[testing]` config table (`fake_approver`, `fake_provider`) exists only in binaries built with `-tags integration` (`internal/config/testing_integration.go`, `cmd/keyhole/testing_integration.go`); normal and release builds reject it. Never add the tag to `make build` or `scripts/build-release.sh`. `test/e2e` builds its own tagged binary and isolates `HOME` and `XDG_*`, so it never touches the real keyring or shows a dialog.
- Build tag `manual`: tests needing a real 1Password account, keyring or GUI; never run in CI.
- Checks on the other OS: when a check needs the OS (Linux or macOS) or architecture the developer is not on, but not a GUI, a real account or a human answering a prompt, run it on a GitHub-hosted runner instead of leaving it as a manual check for someone with that machine. A runner's keyring counts as a scratch keyring, not a real keyring in the sense of the `manual` tag: the macOS runner's login keychain, or on Linux a Secret Service keyring the workflow sets up itself. Ubuntu runners have none, so install `gnome-keyring` and `libsecret-tools`. Run every step that uses the keyring, cleanup included, under `shell: dbus-run-session -- bash -eo pipefail {0}`, since the bus and the keyring stop when the step ends. Each such step first starts and unlocks the keyring with the same dummy password, generated once per job and passed to later steps through `$GITHUB_ENV` (`printf '%s' "$DUMMY" | gnome-keyring-daemon --unlock --components=secrets`). The first one then stores and reads back a dummy item with `secret-tool` to prove the setup works before the check runs. Such a check stores only its own dummy items, and `manual`-tagged tests still never run in CI. `macos-latest` is arm64 and `ubuntu-latest` amd64; when the result may depend on the architecture, also run on the other one (an Intel macOS runner, `ubuntu-24.04-arm`). Use a throwaway branch `ci/<topic>`, based on `origin/main` or the branch under test, that adds a workflow triggered only by pushes to that branch:
  - `permissions: contents: read`, actions pinned per the GitHub Actions rules, and `timeout-minutes` on the job and on every step that may block.
  - Random dummy values only, and no `secrets.*` in the workflow; print lengths, exit codes and whether a value matched, never the value; delete what the check stored in an `if: always()` step.
  - The runner is headless, and its keyring is unlocked (on Linux, once the setup above has passed): a step that would show a prompt blocks until its timeout instead, or on Linux may fail at once as dismissed. Read either as "would prompt", not as a failure, record which one happened, and put the step under `continue-on-error: true` so later steps still run.
  - Record the run URL, the runner's OS version and the results in the pull request. The branch is never merged or opened as a pull request. Once the results are recorded, remove its worktree and local branch (`git worktree remove`, `git branch -D`); the pull request entry is the record, since run logs expire. Ask the operator to delete the remote branch (agents do not delete remote branches).
- Manual check, Linux, before each release that touches `internal/harden` or `internal/secrets/onepassword` (ADR 0012): `keyhole secret test` resolves in the unhardened CLI, so it does not cover this. With the 1Password desktop app unlocked and `[providers.onepassword] auth = "desktop"`, run the hardened daemon twice: once from a terminal (`make build && bin/keyhole daemon`) and once as the installed service (`keyhole service install`). Each time confirm it is hardened (`cat /proc/$(pgrep -f 'keyhole daemon')/environ` fails with permission denied), then `keyhole apply` a project whose server uses an `op://` reference and make one request to it. Pass: the daemon is hardened as above; 1Password's authorization prompt appears at the same moment as the daemon's info line `asking 1Password to authorize keyhole` with `"scheme":"op"` (and a `"hint"`); the prompt names "Unknown Application", the terminal app (for example Konsole) or keyhole, and you record which; and after approving it the server starts with the resolved value. Also deny the prompt once: further requests within 60 s fail with "1Password authorization was denied; keyhole asks again after <time>" without a new prompt, the daemon log has one `backend start failed` warning, and `keyhole status --flush-secrets` makes the next request prompt again. Also leave the prompt unanswered once: after `timeouts.approval` the request fails with "1Password did not answer within <time>", a request to another server with an `op://` reference fails at once with "1Password is waiting for an answer to an earlier prompt" and no second prompt appears, and after you approve the open prompt the next request succeeds without a new one. Record the result (date, 1Password version, the name the prompt showed from the terminal and as the service) in the pull request.
- Packaging (`packaging/`, `scripts/build-release.sh`, `scripts/check-packages.sh`): run `make packages-test`. nfpm is pinned by `NFPM` in `scripts/build-release.sh` and runs through `go run` at that exact version. After a packaging change, also install, run and remove the packages in clean containers, for example `podman run --rm -v "$PWD":/p:ro,Z docker.io/library/ubuntu:24.04 sh -ec 'rm -f /etc/dpkg/dpkg.cfg.d/excludes && apt-get install -y /p/keyhole_0.0.0-snapshot_linux_amd64.deb && keyhole --version && test -e /usr/share/doc/keyhole/README.md && apt-get remove -y keyhole && test ! -e /usr/share/doc/keyhole'` (the image's dpkg config otherwise skips `/usr/share/doc`), and the same with `registry.fedoraproject.org/fedora` and `dnf`; for the other architecture, run the check on a runner (above).
- A package whose tests call `testutil.BuildTestServer` has `func TestMain(m *testing.M) { os.Exit(testutil.Main(m)) }`, which removes the build afterwards; `BuildTestServer` fails the test without it, because otherwise every test run, including each pre-commit hook run, would leave a copy in the temp directory.
- OS-specific code uses `//go:build linux` / `//go:build darwin`; other platforms get stubs returning `errors.ErrUnsupported`.

## Secret-handling rules

- Secrets are never written to disk and never logged.
- Every value leaving a provider is a `secrets.Value`; its `String()`, `GoString()`, `Format` and `LogValue()` print `[REDACTED]`. Only `Value.Reveal()` returns plaintext.
- Plaintext appears only in:
  - child env assembly (`spec.Resolve`: command, args, env, cwd) and the backend process it starts;
  - the HTTP header injection RoundTripper (`upstream/headers.go`);
  - the provider's own code;
  - `upstream.Connect`, which reveals the URL for the transport, and `sanitize`/`urlSecretForms`, which reveal it to redact it from errors;
  - `Resolved.SharedKey`, which hashes revealed values;
  - the 1Password service-account token, which `keyring.Lookup` returns to `onepassword.TokenLookup` as a `string` (the one exception to "return `secrets.Value`");
  - `keyhole secret test`, which reveals a value only to print its length.
  Any new place is a design change: add it here and to `documentation/architecture.md`.
- Never put secret values in errors, test output or fixtures.

## How to add a secret provider

1. Create `internal/secrets/<name>/` implementing the provider interface from `internal/secrets`; return `secrets.Value`, never `string`.
2. Register its reference scheme (`<name>` in `${<name>:ref}`) with the substitution registry.
3. Add unit tests (fake backend) plus a `manual`-tagged test for the real service.
4. For each scheme the package registers whose provider resolves whole sets for `envFrom` (`secrets.SetProvider`), add the scheme to `spec.SetSchemes`. Either way, add a `sets_test.go` covering every provider the package registers, like `internal/secrets/keyring/sets_test.go` (one provider) or `internal/secrets/onepassword/sets_test.go` (several); it fails when a provider and `SetSchemes` disagree.
5. Update `documentation/architecture.md` and `README.md`; add an ADR if the choice is significant.

## How to add a harness emitter

1. Create `internal/harness/<name>/` implementing the `Emitter` interface from `internal/harness`. `Detect` holds the rule by which `--harness auto` recognizes the harness in a project; any cheap, read-only check will do.
2. The emitted file contains only localhost URLs and the endpoint token, never secrets; the client gitignores it.
3. Register it, add golden-file tests, and add a `--harness` value in `cmd/keyhole`.
4. Update `documentation/architecture.md` and `README.md`.

## Dependencies

- Dependencies are vendored (ADR 0013). After any `go.mod` change run `make vendor` and commit `vendor/` in the same commit.
- Never hand-edit `vendor/`. CI fails if `vendor/` differs from `go.mod`/`go.sum`.
- `go.mod`: the `go` directive is major.minor only (`go 1.27`); the exact toolchain is the `toolchain` directive (`toolchain go1.27.5`). CI's setup-go reads the `toolchain` line. Bump the toolchain there, never in the `go` line.
- A new dependency needs a license file at its module root and a license in the allowlist of `.github/dependency-review-config.yml` (permissive licenses; `allow-dependencies-licenses` names the few release-tooling packages under others). The release build fails when `scripts/third-party-licenses.sh` finds a module without a license file at its root, and dependency review fails a pull request that adds a license outside the allowlist (ADR 0024).
- Dependabot opens weekly grouped update pull requests for Go modules (it runs `go mod vendor` itself), GitHub Actions and `release/` (`.github/dependabot.yml`). They go through the review process like any other change: review `go.mod`/`go.sum`, the lockfile or the pins, and the release notes of what was bumped, especially across a major version. Dependabot does not see the tool versions pinned in the Makefile and `scripts/build-release.sh` (golangci-lint, govulncheck, nfpm); bump those by hand.

## Node (release tooling only)

- Node is used only by the release workflow, to run semantic-release. keyhole itself, its build and its tests never need Node.
- Versions are pinned exactly and enforced:
  - Node: `release/.nvmrc` (read by nvm locally and by `actions/setup-node` in CI), repeated as `engines.node` in `release/package.json`.
  - pnpm: `packageManager` in `release/package.json` (`pnpm@<version>+sha512.<hash>`; pnpm switches to that exact, hash-checked version), repeated as `engines.pnpm`.
  - `engineStrict: true` in `release/pnpm-workspace.yaml`, so any other Node or pnpm version fails the install.
  - semantic-release and its plugins: exact versions in `release/package.json`, locked in `release/pnpm-lock.yaml`; CI runs `pnpm install --frozen-lockfile`. pnpm does not run dependency build scripts unless allowed.
- Locally: install Node with [nvm](https://github.com/nvm-sh/nvm) and pnpm with `npm install -g pnpm`, then `cd release && nvm install && pnpm install --frozen-lockfile`. Dry run: `GITHUB_TOKEN=$(gh auth token) pnpm exec semantic-release --dry-run --no-ci --branches <branch>`.
- To update: change `.nvmrc` and `engines.node` together; `pnpm self-update <version>` for pnpm (then match `engines.pnpm`); `pnpm add --save-exact <pkg>@<version>` for tooling. Commit `package.json` and `pnpm-lock.yaml` together. `release/node_modules/` is gitignored.

## GitHub Actions

- Use only the newest release of each action, pinned to its full commit SHA with the version as a comment: `uses: actions/checkout@<40-hex sha> # v7.0.1`. Never reference a tag or branch.
- Resolve the SHA from the release tag (dereference annotated tags): `gh api repos/<owner>/<repo>/git/ref/tags/<tag>`, then `gh api repos/<owner>/<repo>/git/tags/<sha>` when the object type is `tag`.
- Prefer official `actions/*` actions. Do not add wrapper actions that install unpinned packages at run time; pin such tools in a lockfile instead.
- The repository allows only actions by GitHub (`actions/*`, `github/*`) and an allowlist of third-party actions as `owner/repo@*` patterns (Settings → Actions → General), and requires full-SHA pins. A new third-party action is blocked until the operator adds it there: name it in the pull request. List the allowlist with `gh api repos/keyhole-mcp/keyhole/actions/permissions/selected-actions`.
- Workflow-level `permissions` are `contents: read` or `{}`; each job that writes asks for its own write permissions. A workflow started by `workflow_run` never checks out a ref or SHA taken from the triggering run (`github.event.workflow_run.*`); the release workflow checks out `main` at `github.sha` (its tip when CI finished) and releases only when that is the commit CI passed; semantic-release refuses if `main` moves later. OpenSSF Scorecard flags both patterns (Token-Permissions, Dangerous-Workflow).
- When bumping an action across a major version, read its release notes for breaking changes and update the inputs in the same commit.
- Rulesets (Settings → Rules): `main` takes changes only through pull requests, merged as merge commits with every conversation resolved, and blocks force pushes and deletion. Its required checks are `ci-ok`, `govulncheck` and `dependency-review`, and the branch must be up to date with `main` before merging: after another pull request merges, rebase onto `origin/main` and let CI run again. `ci-ok`, the last job in `ci.yml`, fails when any other CI job failed or was cancelled, because the matrix jobs report under other names when they are skipped. A new job in `ci.yml` goes into `ci-ok`'s `needs`, and a new workflow that must gate merging goes into the ruleset. A second ruleset blocks deleting or moving `v*` tags; semantic-release still creates them.
- Workflows besides CI and release: `vulncheck.yml` runs govulncheck on pull requests, pushes to `main` and weekly; `fuzz.yml` runs `make fuzz` every three days and on demand, keeps the inputs it found in the Actions cache so each run continues from the last (the schedule normally stays inside the cache's 7-day eviction), and uploads a failing input as an artifact; `dependency-review.yml` checks the dependencies a pull request adds or updates for vulnerabilities and licenses; `scorecard.yml` runs OpenSSF Scorecard on `main` and weekly and publishes its results (the README badge); `rerun-no-runner.yml` re-runs the failed jobs of a CI or Release run when GitHub cancelled some of them because no runner picked them up and nothing else failed, waits for each new attempt, and stops after three re-runs (ADR 0028). `scorecard.yml` must keep to the Scorecard API's rules, or its results are rejected: no top-level `env` or `defaults`, no workflow-level write permissions, `id-token: write` only in the analysis job, and in that job only `actions/checkout`, `actions/upload-artifact`, `github/codeql-action/upload-sarif` and `ossf/scorecard-action`. Dependency review and Scorecard skip themselves while the repository is private.
- The release build attests build provenance for each tarball and package with `actions/attest` (ADR 0024), which needs the job's `id-token` and `attestations` write permissions.

## Review process

Every change is reviewed by an independent reviewer before it is pushed to a branch others build on, before a pull request leaves draft, and before merging: a human, or a separate agent session that did not write the change and starts without the author's conversation. Pushing to a draft pull request only to run CI is fine; the review still happens before the change is marked ready. Self-review and green CI do not replace the review. CI runs the full matrix, macOS legs included, on drafts too (ADR 0025), and the `main` ruleset blocks merging until its required checks pass. A pull request that changes only Markdown or `documentation/`, or a push to `main` with no other change since the last release, skips the test and release-build jobs. This applies to small follow-up fixes as much as to features.

In Claude Code the independent reviewer is the `reviewer` subagent (`.claude/agents/reviewer.md`). It cannot use the edit tools, and its instructions limit Bash to read-only and verification commands, except for writing its report to a file outside the main clone and all its worktrees when the caller names one (Bash itself can still write, so read-only rests on that instruction). It is pinned to the `opus` model; move it to a stronger model when one becomes available. This section is its checklist. In other harnesses, or by hand, follow the same steps.

1. **Scope.** Before starting, write down the base commit's full SHA as `BASE` (`git rev-parse HEAD`), so it survives across shells and sessions; for a whole pull request run `git fetch origin` and use `BASE=$(git merge-base origin/main HEAD)`. The review covers exactly `BASE..HEAD`. Never use `HEAD~1` for a multi-commit change.
2. **Package.** Give the reviewer the change as a file, not pasted text: `git log --oneline BASE..HEAD`, `git diff --stat BASE..HEAD` and `git diff -U10 BASE..HEAD -- ':!vendor'`, plus the requirement being implemented. Review dependency bumps through `go.mod`/`go.sum` and the release notes of the bumped module, not the full `vendor/` diff.
3. **What the reviewer checks.**
   - The change does what was asked, and nothing that was not.
   - Secret-handling rules (above): no plaintext outside the allowed places, nothing secret in errors, logs, tests or fixtures.
   - Security boundaries: the approval gate covers every path that resolves secrets or starts a local process; the data plane, control socket and harness files stay as documented.
   - Tests: written first, fail without the change, exercise behaviour rather than grep source, cover error paths; concurrency changes pass `-race` repeatedly (`-count=50`).
   - CI and release changes: actions pinned per the GitHub Actions rules, every pinned SHA matches its tag, the workflow still reaches the release path it is meant to.
   - Docs updated per the documentation rules, and accurate.
4. **Findings** are graded Critical, Important or Minor, each with file:line, a concrete failure scenario and a suggested fix. The reviewer also states what it verified clean and which commands it ran, with their results, and lists out-of-scope observations separately. Critical and Important are fixed before the change is pushed for others to build on, marked ready or merged. Minor ones are fixed or listed in the pull request description.
5. **Fixes are re-reviewed.** A fix round gets its own review of the fix range only (`FIX_BASE..HEAD`), checking that each finding is resolved and nothing new broke. A reviewer's out-of-scope observations are recorded in the pull request, not folded into the fix.
6. **Before marking ready,** one whole-branch review covers every commit the pull request adds, with the earlier findings at hand. Merging can trigger a release, so this review also confirms the release workflow is ready.
7. **Marking ready.** The author marks the pull request ready (`gh pr ready`) without asking the operator once all of these hold, and then tells the operator it is ready to merge. Only the operator merges.
   - The reviews cover the pull request's current head: the whole-branch review, plus a fix-round review of any commit pushed after it, with no open Critical or Important findings.
   - CI passed on the head commit, including the checks the `main` ruleset requires (`ci-ok`, `govulncheck`, `dependency-review`); a required check its `if:` skipped counts as passed. A job that GitHub cancelled because no runner picked it up ("not acquired by Runner") counts neither as passed nor as a failure of the change. `rerun-no-runner.yml` re-runs it up to three times, but not when another job of the run also failed; then, or when that workflow's run fails, re-run it with `gh run rerun <run-id> --failed`. Its run also fails when a re-run made CI on `main` pass but no Release run followed: the next CI run on `main` releases, or re-run that CI run by hand.
   - Every manual check that the change needs before a release (such as the Linux 1Password check under Testing rules) or that a review asked for is done and its result is in the pull request. The operator runs the checks that need a person.
   - The pull request description is up to date (step 8).

   Before pushing to a pull request that is already ready, put it back to draft (`gh pr ready --undo`): GitHub keeps it ready and the ruleset checks only CI, so the operator could merge an unreviewed fix. Mark it ready again once all of the above holds for the new head.
8. **Record it.** The pull request description says which commit ranges were reviewed, and lists open Minor findings and each manual check with its result, or as still to do while the pull request is a draft.

Documentation-only typo fixes may skip steps 1–6 and the review condition of step 7; anything touching code, tests, CI, release tooling, dependencies or ADR decisions may not.

## Commit rules

- Conventional Commits only: `<type>(<scope>)!: <description>` with types feat, fix, perf, refactor, docs, test, build, ci, chore, revert, style. The `commit-msg` hook enforces it.
- Never use `--no-verify`; never bypass hooks.
- Never hand-edit versions, tags or a changelog. semantic-release creates them from commit messages.

## Documentation maintenance

- `README.md` and `documentation/architecture.md` describe the current state only. No history, no account of the decision process, no alternatives. Rewrite them in place.
- The decision trail lives only in ADRs and version history (commits, tags, release notes).
- Changes to architecture, control API, config schema, reference syntax or secret flow update `architecture.md` in the same commit.
- Significant or hard-to-reverse decisions add an ADR (Status/Context/Decision/Consequences, at most one page). Once an ADR is on `main` it is never rewritten, only superseded (`Superseded by NNNN`) or, when a later ADR changes part of it, marked `Accepted, amended by NNNN` in its Status line and the index; an ADR that exists only on an unmerged branch is edited in place; `documentation/adr/README.md` is the index.
- User-visible changes update `README.md`. Dev-workflow changes update `AGENTS.md`.

## Definition of done

- Tests written first and passing (`make test`; `make test-integration` when relevant); `make vet`, gofmt and `make lint` clean.
- No secrets in code, logs or tests.
- Docs updated per the rules above.
- Independently reviewed per the review process, with Critical and Important findings fixed and re-reviewed.
- Final message lists which docs were touched, or says why none apply.
- Final message lists every changed file by its absolute path inside the worktree: everything changed since `git merge-base origin/main HEAD`, plus uncommitted and untracked files, with deleted files marked as deleted. For example `/home/me/keyhole/.claude/worktrees/oauth/internal/oauth/store.go`; never a path in the main clone or a path relative to the repository.
