VERSION ?= dev
# Keep in sync with the golangci-lint version in .github/workflows/ci.yml.
GOLANGCI_LINT_VERSION := v2.16.0
GOVULNCHECK_VERSION := v1.11.0
LDFLAGS := -X github.com/keyhole-mcp/keyhole/internal/version.Version=$(VERSION)

.PHONY: setup vendor build test test-integration lint vulncheck fmt hooks-test licenses-test archive-test rerun-test release-snapshot packages-test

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

# Lints the code built for Linux and for macOS, whatever the host: each run
# sees only the files of its GOOS. Built for the host first, since GOOS=darwin
# would also apply to building the tool.
lint:
	GOBIN=$(CURDIR)/bin go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)
	GOOS=linux bin/golangci-lint run
	GOOS=darwin bin/golangci-lint run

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
