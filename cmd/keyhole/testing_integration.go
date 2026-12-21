//go:build integration

package main

import (
	"log/slog"

	"github.com/keyhole-mcp/keyhole/internal/approval"
	"github.com/keyhole-mcp/keyhole/internal/config"
	"github.com/keyhole-mcp/keyhole/internal/daemon"
	"github.com/keyhole-mcp/keyhole/internal/secrets"
)

func init() { applyTesting = wireTesting }

// wireTesting installs the fake approver and provider named by [testing].
func wireTesting(cfg config.Config, o *daemon.Overrides, log *slog.Logger) {
	t := cfg.Testing
	if t.FakeApprover != "" {
		o.Approver = &approval.Fake{Answer: t.FakeApprover == "allow"}
		log.Warn("TESTING BUILD: native approval dialog replaced by a fake approver", "answer", t.FakeApprover)
	}
	if t.FakeProvider.Scheme != "" {
		o.Providers = []secrets.Provider{&secrets.Fake{SchemeName: t.FakeProvider.Scheme, Values: t.FakeProvider.Values}}
		log.Warn("TESTING BUILD: secret providers replaced by an in-memory fake", "scheme", t.FakeProvider.Scheme)
	}
}
