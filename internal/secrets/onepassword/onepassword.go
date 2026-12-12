// Package onepassword is the 1Password secret provider. It registers the
// "op" scheme (vault items) and the "op-env" scheme (Environment variables
// and whole Environments for envFrom).
package onepassword

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/mahe-fi/keyhole/internal/config"
	"github.com/mahe-fi/keyhole/internal/secrets"
)

// TokenLookup fetches the service-account token from the keyring account
// named in the config. The daemon wires it to the keyring provider's lookup;
// the default reports that it is not configured.
var TokenLookup = func(context.Context, string) (string, error) {
	return "", errors.New("1Password service-account token lookup not configured")
}

// opAPI is the slice of the 1Password SDK that keyhole uses.
type opAPI interface {
	Resolve(ctx context.Context, ref string) (string, error)
	EnvGetSecret(ctx context.Context, env, name string) (string, error)
	EnvListSecrets(ctx context.Context, env string) (map[string]string, error)
}

// clientFunc builds the real client. token is empty for desktop auth.
type clientFunc func(ctx context.Context, cfg config.OnePasswordConfig, token string) (opAPI, error)

// lazy creates the client on first use. A failed creation is not cached, so
// the next call retries (for example after the user unlocks 1Password).
type lazy struct {
	cfg config.OnePasswordConfig
	mk  clientFunc

	mu  sync.Mutex
	api opAPI
}

func newLazy(cfg config.OnePasswordConfig, mk clientFunc) *lazy {
	return &lazy{cfg: cfg, mk: mk}
}

func (l *lazy) get(ctx context.Context) (opAPI, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.api != nil {
		return l.api, nil
	}
	var token string
	if l.cfg.Auth == "service-account" {
		t, err := TokenLookup(ctx, l.cfg.ServiceAccountTokenKeyringAccount)
		if err != nil {
			return nil, fmt.Errorf("1password: service-account token: %w", err)
		}
		token = t
	}
	api, err := l.mk(ctx, l.cfg, token)
	if err != nil {
		return nil, fmt.Errorf("1password: create client: %w", err)
	}
	l.api = api
	return api, nil
}

type opProvider struct {
	get func(context.Context) (opAPI, error)
}

func (p *opProvider) Scheme() string { return "op" }

// Resolve resolves a full op://vault/item/field reference.
func (p *opProvider) Resolve(ctx context.Context, ref string) (secrets.Value, error) {
	api, err := p.get(ctx)
	if err != nil {
		return secrets.Value{}, err
	}
	s, err := api.Resolve(ctx, ref)
	if err != nil {
		return secrets.Value{}, fmt.Errorf("1password: resolve %q: %w", ref, err)
	}
	return secrets.NewValue(s), nil
}

type envProvider struct {
	get func(context.Context) (opAPI, error)
}

func (p *envProvider) Scheme() string { return "op-env" }

// Resolve resolves "<env>/<VAR>", splitting on the last slash.
func (p *envProvider) Resolve(ctx context.Context, path string) (secrets.Value, error) {
	i := strings.LastIndex(path, "/")
	if i <= 0 || i == len(path)-1 {
		return secrets.Value{}, fmt.Errorf("1password: op-env reference %q must be <environment>/<VAR>", path)
	}
	env, name := path[:i], path[i+1:]
	api, err := p.get(ctx)
	if err != nil {
		return secrets.Value{}, err
	}
	s, err := api.EnvGetSecret(ctx, env, name)
	if err != nil {
		return secrets.Value{}, fmt.Errorf("1password: environment %q variable %q: %w", env, name, err)
	}
	return secrets.NewValue(s), nil
}

// ResolveSet returns every variable of the Environment ref.
func (p *envProvider) ResolveSet(ctx context.Context, ref string) (map[string]secrets.Value, error) {
	api, err := p.get(ctx)
	if err != nil {
		return nil, err
	}
	m, err := api.EnvListSecrets(ctx, ref)
	if err != nil {
		return nil, fmt.Errorf("1password: environment %q: %w", ref, err)
	}
	out := make(map[string]secrets.Value, len(m))
	for k, v := range m {
		out[k] = secrets.NewValue(v)
	}
	return out, nil
}

// shared is the one lazily created client used by both schemes. It is
// replaced when the config it was built for changes.
var (
	sharedMu  sync.Mutex
	sharedCfg config.OnePasswordConfig
	shared    *lazy
)

func sharedLazy(cfg config.OnePasswordConfig) *lazy {
	sharedMu.Lock()
	defer sharedMu.Unlock()
	if shared == nil || sharedCfg != cfg {
		shared, sharedCfg = newLazy(cfg, newSDKClient), cfg
	}
	return shared
}

func opFactory(cfg config.Config) (secrets.Provider, error) {
	if !cfg.Providers.OnePassword.Enabled {
		return nil, nil
	}
	return &opProvider{get: sharedLazy(cfg.Providers.OnePassword).get}, nil
}

func envFactory(cfg config.Config) (secrets.Provider, error) {
	if !cfg.Providers.OnePassword.Enabled {
		return nil, nil
	}
	return &envProvider{get: sharedLazy(cfg.Providers.OnePassword).get}, nil
}

func init() {
	secrets.Register("op", opFactory)
	secrets.Register("op-env", envFactory)
}
