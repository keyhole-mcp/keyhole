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

	sdk "github.com/1password/onepassword-sdk-go"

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
// the next call retries (for example after the user unlocks 1Password). A
// client whose call fails with a connection-type error is dropped and the
// call retried once with a new client, so a restarted or relocked desktop
// app does not leave a broken client cached.
type lazy struct {
	cfg config.OnePasswordConfig
	mk  clientFunc

	mu  sync.Mutex
	api opAPI
	gen uint64 // incremented for every created client
}

func newLazy(cfg config.OnePasswordConfig, mk clientFunc) *lazy {
	return &lazy{cfg: cfg, mk: mk}
}

func (l *lazy) get(ctx context.Context) (opAPI, error) {
	api, _, err := l.acquire(ctx)
	return api, err
}

// acquire returns the cached client and its generation, creating it if needed.
func (l *lazy) acquire(ctx context.Context) (opAPI, uint64, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.api != nil {
		return l.api, l.gen, nil
	}
	var token string
	if l.cfg.Auth == "service-account" {
		t, err := TokenLookup(ctx, l.cfg.ServiceAccountTokenKeyringAccount)
		if err != nil {
			return nil, 0, fmt.Errorf("1password: service-account token: %w", err)
		}
		token = t
	}
	api, err := l.mk(ctx, l.cfg, token)
	if err != nil {
		return nil, 0, fmt.Errorf("1password: create client: %w", err)
	}
	l.gen++
	l.api = api
	return api, l.gen, nil
}

// drop forgets the client of generation gen if it is still the cached one,
// so concurrent failures on one client cause a single recreation.
func (l *lazy) drop(gen uint64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.api != nil && l.gen == gen {
		l.api = nil
	}
}

// do runs f with the client. When f fails with an error that is not
// permanentError, the client is dropped and f runs once more with a new
// client; the retry's error is returned.
func (l *lazy) do(ctx context.Context, f func(opAPI) error) error {
	api, gen, err := l.acquire(ctx)
	if err != nil {
		return err
	}
	err = f(api)
	if err == nil || permanentError(err) {
		return err
	}
	l.drop(gen)
	if ctx.Err() != nil {
		return err
	}
	api, _, err = l.acquire(ctx)
	if err != nil {
		return err
	}
	return f(api)
}

// permanentError reports whether err says the reference, item, field or
// Environment is missing, ambiguous or invalid, or the caller gave up, so a
// new client would fail the same way. The SDK reports these as untyped
// errors carrying the core's message; anything not recognised counts as a
// connection error, because an extra client creation is cheap and a stuck
// client is not.
func permanentError(err error) bool {
	if errors.Is(err, context.Canceled) {
		return true
	}
	var rate *sdk.RateLimitExceededError
	if errors.As(err, &rate) {
		return true
	}
	var session *sdk.DesktopSessionExpiredError
	var auth *sdk.AuthExpiredError
	if errors.As(err, &session) || errors.As(err, &auth) {
		return false
	}
	msg := strings.ToLower(err.Error())
	// A socket or file permission error contains "denied" but is not the
	// user's answer; treat it as transient.
	if strings.Contains(msg, "permission denied") {
		return false
	}
	// The user answered 1Password's own authorization prompt: retrying would
	// prompt again at once.
	for _, m := range userDenialMarkers {
		if strings.Contains(msg, m) {
			return true
		}
	}
	for _, m := range transientMarkers {
		if strings.Contains(msg, m) {
			return false
		}
	}
	for _, m := range permanentMarkers {
		if strings.Contains(msg, m) {
			return true
		}
	}
	return false
}

var (
	// userDenialMarkers win over everything but "permission denied".
	userDenialMarkers = []string{"denied", "declined", "rejected", "dismissed", "cancelled", "canceled"}
	// transientMarkers win over permanentMarkers ("desktop application not
	// found", "invalid session").
	transientMarkers = []string{"connection", "desktop app", "channel", "internal error", "session", "auth", "lock", "not running", "timeout", "timed out"}
	permanentMarkers = []string{"no item matched", "no vault matched", "not found", "cannot be found", "could not be found", "does not exist", "doesn't exist", "no such", "invalid", "not prefixed", "more than one", "duplicate variable"}
)

type opProvider struct {
	do func(context.Context, func(opAPI) error) error
}

func (p *opProvider) Scheme() string { return "op" }

// Resolve resolves a full op://vault/item/field reference.
func (p *opProvider) Resolve(ctx context.Context, ref string) (secrets.Value, error) {
	var s string
	err := p.do(ctx, func(api opAPI) (err error) {
		s, err = api.Resolve(ctx, ref)
		return err
	})
	if err != nil {
		return secrets.Value{}, fmt.Errorf("1password: resolve %q: %w", ref, err)
	}
	return secrets.NewValue(s), nil
}

type envProvider struct {
	do func(context.Context, func(opAPI) error) error
}

func (p *envProvider) Scheme() string { return "op-env" }

// Resolve resolves "<env>/<VAR>", splitting on the last slash.
func (p *envProvider) Resolve(ctx context.Context, path string) (secrets.Value, error) {
	i := strings.LastIndex(path, "/")
	if i <= 0 || i == len(path)-1 {
		return secrets.Value{}, fmt.Errorf("1password: op-env reference %q must be <environment>/<VAR>", path)
	}
	env, name := path[:i], path[i+1:]
	var s string
	err := p.do(ctx, func(api opAPI) (err error) {
		s, err = api.EnvGetSecret(ctx, env, name)
		return err
	})
	if err != nil {
		return secrets.Value{}, fmt.Errorf("1password: environment %q variable %q: %w", env, name, err)
	}
	return secrets.NewValue(s), nil
}

// ResolveSet returns every variable of the Environment ref.
func (p *envProvider) ResolveSet(ctx context.Context, ref string) (map[string]secrets.Value, error) {
	var m map[string]string
	err := p.do(ctx, func(api opAPI) (err error) {
		m, err = api.EnvListSecrets(ctx, ref)
		return err
	})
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
	return &opProvider{do: sharedLazy(cfg.Providers.OnePassword).do}, nil
}

func envFactory(cfg config.Config) (secrets.Provider, error) {
	if !cfg.Providers.OnePassword.Enabled {
		return nil, nil
	}
	return &envProvider{do: sharedLazy(cfg.Providers.OnePassword).do}, nil
}

func init() {
	secrets.Register("op", opFactory)
	secrets.Register("op-env", envFactory)
}
