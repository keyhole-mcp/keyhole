# Contributing to keyhole

Bug reports, feature requests and pull requests are welcome. Report security vulnerabilities privately, as [SECURITY.md](SECURITY.md) describes, never in a public issue or pull request.

The full development rules, for people and coding agents alike, are in [AGENTS.md](AGENTS.md). This page is the short version.

## Reporting a bug or requesting a feature

Open an issue on GitHub. For a bug, include the keyhole version (`keyhole --version`), your OS and architecture, the steps to reproduce, and what you expected. Never include real secrets: use dummy values in examples and logs.

## Setting up

You need Go (the version in `go.mod`) and a C compiler for CGO. keyhole runs on Linux and macOS only.

```sh
git clone https://github.com/keyhole-mcp/keyhole.git
cd keyhole
make setup   # enables the git hooks in .githooks/
make build   # builds bin/keyhole
```

The pre-commit hook runs gofmt, `go vet` and the short tests; the commit-msg hook checks the commit message format. Never bypass them with `--no-verify`.

## Making a change

1. Fork the repository and create a branch from `main`.
2. Write tests first. New functionality and bug fixes need automated tests: a bug fix comes with a test that fails without it. Tests that start processes or open sockets go behind the `integration` build tag; tests that need a real 1Password account, keyring or GUI go behind the `manual` tag and never run in CI.
3. Follow the secret-handling rules in [AGENTS.md](AGENTS.md#secret-handling-rules): secrets are never written to disk, never logged, and never put in errors, test output or fixtures.
4. Update the documentation the change affects: `README.md` for user-visible changes, `documentation/architecture.md` for architecture, the control API, the config schema or the secret flow, and an ADR in `documentation/adr/` for a significant decision.
5. Before submitting, run:

   ```sh
   make test               # unit tests with -race
   make test-integration   # integration and end-to-end tests
   make vet                # go vet, including the tagged test files
   make lint               # golangci-lint for the Linux and macOS code
   ```

   All four must pass. CI runs them on Linux and macOS as well.

## Commit messages

Commits follow [Conventional Commits](https://www.conventionalcommits.org/): `<type>(<scope>): <description>`, with type one of `feat`, `fix`, `perf`, `refactor`, `docs`, `test`, `build`, `ci`, `chore`, `revert` or `style`, and `!` after the scope for a breaking change. Releases and the changelog are generated from these messages, so do not edit versions, tags or a changelog by hand.

## Pull requests

Open the pull request against `main`. Describe what the change does and why, and how you tested it. Every pull request is reviewed before it is merged, and CI must pass: tests on Linux and macOS, lint, vulnerability and dependency checks. Dependencies are vendored: after changing `go.mod`, run `make vendor` and commit `vendor/` in the same commit.

## License

keyhole is licensed under the [Apache License 2.0](LICENSE). By submitting a contribution you agree that it is licensed under the same terms.
