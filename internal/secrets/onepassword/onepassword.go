// Package onepassword is the 1Password secret provider. It registers the
// "op" scheme (vault items) and the "op-env" scheme (Environment variables
// and whole Environments for envFrom).
package onepassword

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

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
// the next call retries (for example after the user unlocks 1Password),
// except when the user denied the desktop app's authorization prompt: that
// answer is remembered for denialCooldown (or until forgetDenial), so that
// every request does not prompt again. A client whose call fails with a
// connection-type error is dropped and the call retried once with a new
// client, so a restarted or relocked desktop app does not leave a broken
// client cached. Every desktop-auth client creation (which makes 1Password
// prompt) is logged at info level, naming the reference scheme.
type lazy struct {
	cfg config.OnePasswordConfig
	mk  clientFunc

	now func() time.Time
	log *slog.Logger // nil: slog.Default() at the time of logging

	mu          sync.Mutex
	api         opAPI
	gen         uint64 // incremented for every created client
	denied      error  // the wrapped denial returned until deniedUntil
	deniedUntil time.Time
}

// promptLogMessage is logged each time keyhole creates a desktop-auth
// client, which normally makes 1Password show its authorization prompt, so
// the user can match the prompt to keyhole.
const promptLogMessage = "asking 1Password to authorize keyhole"

// PromptHint, when not empty, is added to the prompt log line as the "hint"
// attribute. The daemon sets it to HardenedPromptHint(runtime.GOOS); the CLI
// leaves it empty because it is not hardened. Set it before resolving.
var PromptHint string

// HardenedPromptHint is the hint for the hardened daemon on goos. On Linux
// 1Password cannot read the non-dumpable daemon's /proc/<pid>/exe, so its
// prompt does not name keyhole; elsewhere there is no hint.
func HardenedPromptHint(goos string) string {
	if goos != "linux" {
		return ""
	}
	return `the prompt may name "Unknown Application" or the terminal that started the daemon`
}

// denialCooldown is how long a denied authorization is remembered.
const denialCooldown = 60 * time.Second

func newLazy(cfg config.OnePasswordConfig, mk clientFunc) *lazy {
	return &lazy{cfg: cfg, mk: mk, now: time.Now}
}

// forgetDenial lets the next call create a client (and so prompt) again.
func (l *lazy) forgetDenial() {
	l.mu.Lock()
	l.denied, l.deniedUntil = nil, time.Time{}
	l.mu.Unlock()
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
	if l.denied != nil {
		if l.now().Before(l.deniedUntil) {
			return nil, 0, l.denied
		}
		l.denied = nil
	}
	// A caller cancelled while it waited (for example behind an open prompt)
	// must not open a prompt nobody waits for.
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	var token string
	if l.cfg.Auth == "service-account" {
		t, err := TokenLookup(ctx, l.cfg.ServiceAccountTokenKeyringAccount)
		if err != nil {
			return nil, 0, fmt.Errorf("1password: service-account token: %w", err)
		}
		token = t
	}
	if l.cfg.Auth == "desktop" {
		args := []any{"scheme", schemeFrom(ctx)}
		if PromptHint != "" {
			args = append(args, "hint", PromptHint)
		}
		l.logger().Info(promptLogMessage, args...)
	}
	api, err := l.mk(ctx, l.cfg, token)
	if err != nil {
		if l.rememberDenial(ctx, err) {
			l.deniedUntil = l.now().Add(denialCooldown)
			l.denied = fmt.Errorf("1Password authorization was denied; keyhole asks again after %s (or after keyhole status --flush-secrets): %w",
				l.deniedUntil.Format(time.TimeOnly), err)
			return nil, 0, l.denied
		}
		return nil, 0, fmt.Errorf("1password: create client: %w", err)
	}
	l.gen++
	l.api = api
	return api, l.gen, nil
}

func (l *lazy) logger() *slog.Logger {
	if l.log != nil {
		return l.log
	}
	return slog.Default()
}

// schemeKey carries the reference scheme ("op" or "op-env") of the request
// into the shared lazy client, for the prompt log line.
type schemeKey struct{}

func withScheme(ctx context.Context, scheme string) context.Context {
	return context.WithValue(ctx, schemeKey{}, scheme)
}

func schemeFrom(ctx context.Context) string {
	s, _ := ctx.Value(schemeKey{}).(string)
	return s
}

// rememberDenial reports whether the creation error err is the user's answer
// to the desktop app's authorization prompt, so it is cached for
// denialCooldown. A cancelled or timed-out caller is not an answer, and a
// service account has no prompt to deny. ctx is checked when mk returns: a
// denial given while the request was live is remembered even if the caller
// cancels afterwards; one that arrives after the request was cancelled is not.
func (l *lazy) rememberDenial(ctx context.Context, err error) bool {
	if l.cfg.Auth != "desktop" || ctx.Err() != nil ||
		errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	return userDenial(err)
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
	if userDenial(err) {
		return true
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

// userDenial reports whether err is the user's answer to 1Password's own
// authorization prompt. A socket or file "permission denied" is not.
func userDenial(err error) bool {
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "permission denied") {
		return false
	}
	for _, m := range userDenialMarkers {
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
	do    func(context.Context, func(opAPI) error) error
	flush func()
}

// Flush forgets a remembered authorization denial.
func (p *opProvider) Flush() {
	if p.flush != nil {
		p.flush()
	}
}

func (p *opProvider) Scheme() string { return "op" }

// Resolve resolves a full op://vault/item/field reference.
func (p *opProvider) Resolve(ctx context.Context, ref string) (secrets.Value, error) {
	ctx = withScheme(ctx, p.Scheme())
	var s string
	err := p.do(ctx, func(api opAPI) (err error) {
		s, err = api.Resolve(ctx, ref)
		return err
	})
	if err != nil {
		return secrets.Value{}, fmt.Errorf("1password: %w", err) // the Resolver names ref
	}
	return secrets.NewValue(s), nil
}

type envProvider struct {
	do    func(context.Context, func(opAPI) error) error
	flush func()
}

// Flush forgets a remembered authorization denial.
func (p *envProvider) Flush() {
	if p.flush != nil {
		p.flush()
	}
}

func (p *envProvider) Scheme() string { return "op-env" }

// Resolve resolves "<env>/<VAR>", splitting on the last slash.
func (p *envProvider) Resolve(ctx context.Context, path string) (secrets.Value, error) {
	i := strings.LastIndex(path, "/")
	if i <= 0 || i == len(path)-1 {
		return secrets.Value{}, errors.New("1password: op-env reference must be <environment>/<VAR>") // the Resolver names path
	}
	env, name := path[:i], path[i+1:]
	ctx = withScheme(ctx, p.Scheme())
	var s string
	err := p.do(ctx, func(api opAPI) (err error) {
		s, err = api.EnvGetSecret(ctx, env, name)
		return err
	})
	if err != nil {
		return secrets.Value{}, fmt.Errorf("1password: %w", err) // the Resolver names path
	}
	return secrets.NewValue(s), nil
}

// ResolveSet returns every variable of the Environment ref.
func (p *envProvider) ResolveSet(ctx context.Context, ref string) (map[string]secrets.Value, error) {
	ctx = withScheme(ctx, p.Scheme())
	var m map[string]string
	err := p.do(ctx, func(api opAPI) (err error) {
		m, err = api.EnvListSecrets(ctx, ref)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("1password: %w", err) // the Resolver names ref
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
	l := sharedLazy(cfg.Providers.OnePassword)
	return &opProvider{do: l.do, flush: l.forgetDenial}, nil
}

func envFactory(cfg config.Config) (secrets.Provider, error) {
	if !cfg.Providers.OnePassword.Enabled {
		return nil, nil
	}
	l := sharedLazy(cfg.Providers.OnePassword)
	return &envProvider{do: l.do, flush: l.forgetDenial}, nil
}

func init() {
	secrets.Register("op", opFactory)
	secrets.Register("op-env", envFactory)
}
