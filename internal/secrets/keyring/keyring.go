// Package keyring provides the "keyring" secret scheme backed by the OS
// keyring (service "keyhole").
package keyring

import (
	"context"
	"errors"
	"fmt"

	gokeyring "github.com/zalando/go-keyring"

	"github.com/keyhole-mcp/keyhole/internal/config"
	"github.com/keyhole-mcp/keyhole/internal/secrets"
)

// Service is the keyring service name under which accounts are stored.
const Service = "keyhole"

// Set stores value under account.
func Set(account, value string) error {
	return gokeyring.Set(Service, account, value)
}

// Lookup returns the plaintext stored under account. A missing entry wraps
// secrets.ErrNotFound. Callers own the plaintext and must not log it.
func Lookup(_ context.Context, account string) (string, error) {
	s, err := gokeyring.Get(Service, account)
	if err != nil {
		if errors.Is(err, gokeyring.ErrNotFound) {
			return "", fmt.Errorf("keyring account %q: %w", account, secrets.ErrNotFound)
		}
		return "", fmt.Errorf("keyring account %q: %w", account, err)
	}
	return s, nil
}

type provider struct{}

func (provider) Scheme() string { return "keyring" }

func (provider) Resolve(ctx context.Context, path string) (secrets.Value, error) {
	s, err := Lookup(ctx, path)
	if err != nil {
		return secrets.Value{}, err
	}
	return secrets.NewValue(s), nil
}

func factory(cfg config.Config) (secrets.Provider, error) {
	if !cfg.Providers.Keyring.Enabled {
		return nil, nil
	}
	return provider{}, nil
}

func init() { secrets.Register("keyring", factory) }
