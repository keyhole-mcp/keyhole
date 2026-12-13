//go:build integration

package config

import "fmt"

// TestingConfig is the test-only [testing] table. It is compiled into
// binaries built with -tags integration and nothing else.
type TestingConfig struct {
	// FakeApprover is "allow" or "deny"; it replaces the native dialog.
	FakeApprover string `toml:"fake_approver"`
	// FakeProvider replaces all secret providers with an in-memory one.
	FakeProvider FakeProviderConfig `toml:"fake_provider"`
}

// FakeProviderConfig describes the in-memory provider.
type FakeProviderConfig struct {
	Scheme string            `toml:"scheme"`
	Values map[string]string `toml:"values"`
}

func (c Config) validateTesting() error {
	t := c.Testing
	if t == nil {
		return nil
	}
	switch t.FakeApprover {
	case "", "allow", "deny":
	default:
		return fmt.Errorf("testing.fake_approver: must be \"allow\" or \"deny\", got %q", t.FakeApprover)
	}
	if len(t.FakeProvider.Values) > 0 && t.FakeProvider.Scheme == "" {
		return fmt.Errorf("testing.fake_provider.scheme: required when values are set")
	}
	return nil
}
