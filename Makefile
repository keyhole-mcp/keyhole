VERSION ?= dev
# Keep in sync with the golangci-lint version in .github/workflows/ci.yml.
GOLANGCI_LINT_VERSION := v2.16.0
GOVULNCHECK_VERSION := v1.11.0
LDFLAGS := -X github.com/keyhole-mcp/keyhole/internal/version.Version=$(VERSION)

.PHONY: setup vendor build test test-integration vet lint vulncheck fuzz fmt hooks-test licenses-test archive-test rerun-test release-snapshot packages-test

setup:
	git config core.hooksPath .githooks

vendor:
	go mod tidy && go mod vendor

build:
	go build -ldflags "$(LDFLAGS)" -o bin/keyhole ./cmd/keyhole

test:
	go test -race ./...

test-integration:
	go test -race -tags integration ./...

# Vets the default build and the files behind the integration and manual
# tags, which a plain `go vet ./...` skips.
vet:
	go vet ./...
	go vet -tags integration,manual ./...

# Fuzzes the reference parser beyond its seed inputs, FUZZTIME (default 60s)
# per target; go test -fuzz takes one target at a time. A failing input is
# written to internal/subst/testdata/fuzz/<target>/; the inputs found so far
# are kept in the Go build cache ($$(go env GOCACHE)/fuzz).
FUZZTIME ?= 60s
FUZZ_TARGETS := FuzzExpand FuzzExpandPieces
fuzz:
	for t in $(FUZZ_TARGETS); do \
		go test -run='^$$' -fuzz="^$$t\$$" -fuzztime=$(FUZZTIME) ./internal/subst || exit 1; \
	done

# Lints the code built for Linux and for macOS, whatever the host: each run
# sees only the files of its GOOS. Each OS is linted twice: without build
# tags, and with the integration and manual tags, whose files the first run
# skips (and which leave out the !integration files). Built for the host
# first, since GOOS=darwin would also apply to building the tool.
LINT_TEST_TAGS := integration,manual
lint:
	GOBIN=$(CURDIR)/bin go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)
	GOOS=linux bin/golangci-lint run
	GOOS=linux bin/golangci-lint run --build-tags $(LINT_TEST_TAGS)
	GOOS=darwin bin/golangci-lint run
	GOOS=darwin bin/golangci-lint run --build-tags $(LINT_TEST_TAGS)

# Checks the code built for Linux and for macOS: govulncheck analyses only
# the files of the target OS. Built for the host first, since GOOS=darwin
# would also apply to building the tool.
vulncheck:
	GOBIN=$(CURDIR)/bin go install golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION)
	GOOS=linux bin/govulncheck ./...
	GOOS=darwin bin/govulncheck ./...

fmt:
	git ls-files -z --cached --others --exclude-standard '*.go' ':!vendor' | xargs -0 gofmt -w

hooks-test:
	sh scripts/test-hooks.sh

licenses-test:
	sh scripts/test-licenses.sh

archive-test:
	sh scripts/test-check-archive.sh

rerun-test:
	sh scripts/test-rerun-decision.sh
	sh scripts/test-rerun-no-runner.sh

release-snapshot:
	sh scripts/build-release.sh 0.0.0-snapshot $$(go env GOOS) $$(go env GOARCH)

# Linux only: builds the snapshot tarball, .deb and .rpm for the host
# architecture and checks them (needs objdump, rpm, rpm2cpio, cpio, and
# dpkg-deb or ar).
packages-test:
	sh scripts/build-release.sh 0.0.0-snapshot linux $$(go env GOARCH)
	sh scripts/check-packages.sh 0.0.0-snapshot $$(go env GOARCH)
