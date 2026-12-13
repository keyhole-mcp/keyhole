//go:build !integration

package config

import "errors"

// TestingConfig is the [testing] table, which only integration builds accept.
type TestingConfig map[string]any

func (c Config) validateTesting() error {
	if c.Testing != nil {
		return errors.New("[testing] is only accepted by binaries built with -tags integration")
	}
	return nil
}
