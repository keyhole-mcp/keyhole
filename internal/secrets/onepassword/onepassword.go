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

	"github.com/keyhole-mcp/keyhole/internal/config"
	"github.com/keyhole-mcp/keyhole/internal/secrets"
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

// lazy creates the client on first use and runs every 1Password call.
//
// The SDK's desktop-app calls ignore their context and block in cgo for as
// long as 1Password's prompt stays open, and any desktop call may prompt:
// the SDK authorizes again inside a call once 1Password's authorization has
// lapsed (after 10 idle minutes or a lock). So with desktop auth keyhole makes
// one 1Password call at a time, daemon-wide (client creation included), and a
// caller waits at most until its deadline: the earlier of its context's end
// and wait (timeouts.approval) after it started waiting. At the deadline the
// caller gives up, but the call runs on in the background and keeps the
// gate; until it returns, every other call fails at once, so a stuck prompt
// never causes a second one. A late result counts: a late client is cached
// and a late denial starts the cooldown. Service-account calls never prompt
// and honour their context: they run concurrently with the deadline as their
// context's, and only their client creation takes the gate.
//
// A failed creation is not cached, so the next call retries (for example
// after the user unlocks 1Password), except when the user denied the desktop
// app's authorization prompt, in creation or in a call: that answer is
// remembered for denialCooldown (or until forgetDenial), so that every
// request does not prompt again. A client whose call fails with an error that
// is not permanentError is dropped and the call retried once with a new
// client, so a restarted or relocked desktop app does not leave a broken
// client cached. Every desktop-auth client creation, and every call on a
// client idle for idleReauth, is logged at info level, naming the reference
// scheme, because it normally makes 1Password prompt.
type lazy struct {
	cfg  config.OnePasswordConfig
	mk   clientFunc
	wait time.Duration // the longest a caller waits for 1Password; 0: no limit

	now func() time.Time
	log *slog.Logger // nil: slog.Default() at the time of logging

	// gate holds a token while a 1Password call runs that others must not
	// overlap: every desktop call, and service-account client creation.
	gate chan struct{}

	mu          sync.Mutex
	api         opAPI
	gen         uint64    // incremented for every created client
	lastUse     time.Time // when api last finished a call (or was created)
	denied      error     // the wrapped denial returned until deniedUntil
	deniedUntil time.Time
	stuck       bool          // the call holding gate was abandoned by its caller
	changed     chan struct{} // closed and replaced when stuck becomes true
}

// promptLogMessage is logged each time keyhole creates a desktop-auth
// client, or calls on one idle long enough for 1Password's authorization to
// lapse, either of which normally makes 1Password show its authorization
// prompt, so the user can match the prompt to keyhole.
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

// idleReauth is how long a desktop client may sit unused before its next
// call is logged as a prompt: 1Password's authorization lapses after 10
// minutes of inactivity, and the margin covers clock differences.
const idleReauth = 9*time.Minute + 30*time.Second

// defaultWait matches the default timeouts.approval.
const defaultWait = 60 * time.Second

func newLazy(cfg config.OnePasswordConfig, mk clientFunc) *lazy {
	return &lazy{cfg: cfg, mk: mk, wait: defaultWait, now: time.Now,
		gate: make(chan struct{}, 1), changed: make(chan struct{})}
}

// forgetDenial lets the next call create a client (and so prompt) again.
func (l *lazy) forgetDenial() {
	l.mu.Lock()
	l.denied, l.deniedUntil = nil, time.Time{}
	l.mu.Unlock()
}

func (l *lazy) get(ctx context.Context) (opAPI, error) {
	v, err := l.do(ctx, func(_ context.Context, a opAPI) (any, error) { return a, nil })
	api, _ := v.(opAPI)
	return api, err
}

// callFunc is one SDK call. It returns its result instead of writing to the
// caller's variables, because an abandoned call returns after its caller.
type callFunc func(context.Context, opAPI) (any, error)

// do runs f with the client, within the caller's deadline, and returns f's
// result. When f fails with an error that is not permanentError, the client
// is dropped and f runs once more with a new client; the retry's result is
// returned.
func (l *lazy) do(ctx context.Context, f callFunc) (any, error) {
	wctx, cancel := ctx, context.CancelFunc(func() {})
	if w := l.currentWait(); w > 0 {
		wctx, cancel = context.WithTimeout(ctx, w)
	}
	defer cancel()
	if l.cfg.Auth == "desktop" {
		return l.exclusive(ctx, wctx, func() (any, error) { return l.attempt(ctx, wctx, f) })
	}
	return l.attempt(wctx, wctx, f)
}

func (l *lazy) currentWait() time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.wait
}

// attempt runs f once, and once more with a new client after a non-permanent
// error. ctx is passed to the SDK; the retry and any creation are skipped
// once wctx (the caller's deadline) has ended, so an abandoned call opens no
// prompt nobody waits for.
func (l *lazy) attempt(ctx, wctx context.Context, f callFunc) (any, error) {
	api, gen, err := l.client(ctx, wctx)
	if err != nil {
		return nil, err
	}
	v, err := l.call(ctx, api, gen, f)
	if err == nil || permanentError(err) {
		return v, err
	}
	l.drop(gen)
	if wctx.Err() != nil {
		return nil, err
	}
	api, gen, err = l.client(ctx, wctx)
	if err != nil {
		return nil, err
	}
	return l.call(ctx, api, gen, f)
}

// exclusive runs op holding the gate. It returns op's error, or gives up at
// wctx's end while op runs on; until such an abandoned op returns, every
// other exclusive call fails at once.
func (l *lazy) exclusive(ctx, wctx context.Context, op func() (any, error)) (any, error) {
	if err := l.enter(ctx, wctx); err != nil {
		return nil, err
	}
	type result struct {
		v   any
		err error
	}
	var finished, abandoned bool // guarded by l.mu
	done := make(chan result, 1)
	go func() {
		v, err := op()
		l.mu.Lock()
		finished = true
		if abandoned {
			l.stuck = false
		}
		l.mu.Unlock()
		<-l.gate
		done <- result{v, err}
	}()
	select {
	case r := <-done:
		return r.v, r.err
	case <-wctx.Done():
	}
	l.mu.Lock()
	if finished {
		l.mu.Unlock()
		r := <-done
		return r.v, r.err
	}
	abandoned = true
	l.stuck = true
	close(l.changed)
	l.changed = make(chan struct{})
	l.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return nil, l.noAnswerErr()
}

// enter takes the gate, or fails when the call holding it is abandoned or
// wctx ends first.
func (l *lazy) enter(ctx, wctx context.Context) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		l.mu.Lock()
		if l.stuck {
			l.mu.Unlock()
			return l.stuckErr()
		}
		changed := l.changed
		l.mu.Unlock()
		select {
		case l.gate <- struct{}{}:
			// The gate may free just as the deadline passes: a call
			// started now would be abandoned at once.
			if wctx.Err() != nil {
				<-l.gate
				return l.endErr(ctx)
			}
			return nil
		case <-changed:
		case <-wctx.Done():
			return l.endErr(ctx)
		}
	}
}

// endErr is the error of a caller whose deadline ended: its own context's
// error, or the no-answer error when the approval timeout passed.
func (l *lazy) endErr(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.stuck {
		return l.stuckErrLocked()
	}
	return l.noAnswerErrLocked()
}

func (l *lazy) noAnswerErr() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.noAnswerErrLocked()
}

func (l *lazy) noAnswerErrLocked() error {
	return fmt.Errorf("1Password did not answer within %s; if it shows a prompt, answer it", l.wait)
}

func (l *lazy) stuckErr() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.stuckErrLocked()
}

func (l *lazy) stuckErrLocked() error {
	if l.cfg.Auth == "desktop" {
		return errors.New("1Password is waiting for an answer to an earlier prompt; approve it in 1Password")
	}
	return errors.New("an earlier 1Password request has not returned")
}

// client returns the cached client and its generation, creating it if
// needed. A service-account creation takes the gate itself; desktop callers
// already hold it.
func (l *lazy) client(ctx, wctx context.Context) (opAPI, uint64, error) {
	if api, gen, err, ok := l.cached(); ok {
		return api, gen, err
	}
	if l.cfg.Auth == "desktop" {
		return l.create(ctx, wctx)
	}
	type created struct {
		api opAPI
		gen uint64
	}
	v, err := l.exclusive(ctx, wctx, func() (any, error) {
		api, gen, err := l.create(ctx, wctx)
		return created{api, gen}, err
	})
	if err != nil {
		return nil, 0, err
	}
	c := v.(created)
	return c.api, c.gen, nil
}

// cached returns the cached client, or the remembered denial; ok is false
// when a client must be created.
func (l *lazy) cached() (opAPI, uint64, error, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.api != nil {
		return l.api, l.gen, nil, true
	}
	if l.denied != nil {
		if l.now().Before(l.deniedUntil) {
			return nil, 0, l.denied, true
		}
		l.denied = nil
	}
	return nil, 0, nil, false
}

// create makes a new client; the caller holds the gate.
func (l *lazy) create(ctx, wctx context.Context) (opAPI, uint64, error) {
	if api, gen, err, ok := l.cached(); ok {
		return api, gen, err
	}
	// A caller that gave up (for example while it waited behind an open
	// prompt) must not open a prompt nobody waits for.
	if err := wctx.Err(); err != nil {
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
		l.logPrompt(ctx)
	}
	api, err := l.mk(ctx, l.cfg, token)
	if err != nil {
		if denied := l.rememberDenial(err); denied != nil {
			return nil, 0, denied
		}
		return nil, 0, fmt.Errorf("1password: create client: %w", err)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.gen++
	l.api = api
	l.lastUse = l.now()
	return api, l.gen, nil
}

// call runs f on api (generation gen). With desktop auth, a call on a client
// idle for idleReauth is logged as a prompt, and a denial answered during
// the call drops the client and starts the cooldown.
func (l *lazy) call(ctx context.Context, api opAPI, gen uint64, f callFunc) (any, error) {
	if l.cfg.Auth == "desktop" {
		l.mu.Lock()
		idle := l.now().Sub(l.lastUse) >= idleReauth
		l.mu.Unlock()
		if idle {
			l.logPrompt(ctx)
		}
	}
	v, err := f(ctx, api)
	l.mu.Lock()
	if l.api == api && l.gen == gen {
		l.lastUse = l.now()
	}
	l.mu.Unlock()
	// Only an error about authorization is the answer to a prompt the call
	// showed; an item's or vault's "access denied" is not.
	if err != nil && strings.Contains(strings.ToLower(err.Error()), "authoriz") {
		if denied := l.rememberDenial(err); denied != nil {
			l.drop(gen)
			return nil, denied
		}
	}
	return v, err
}

func (l *lazy) logPrompt(ctx context.Context) {
	args := []any{"scheme", schemeFrom(ctx)}
	if PromptHint != "" {
		args = append(args, "hint", PromptHint)
	}
	l.logger().Info(promptLogMessage, args...)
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

// rememberDenial starts the cooldown and returns the error to report when
// err is the user's answer to the desktop app's authorization prompt, given
// in client creation or in a call; otherwise it returns nil. A service
// account has no prompt to deny, and an error from an ended context is not
// an answer. A denial that arrives after the caller gave up counts too.
func (l *lazy) rememberDenial(err error) error {
	if l.cfg.Auth != "desktop" || errors.Is(err, context.Canceled) ||
		errors.Is(err, context.DeadlineExceeded) || !userDenial(err) {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.deniedUntil = l.now().Add(denialCooldown)
	l.denied = fmt.Errorf("1Password authorization was denied; keyhole asks again after %s (or after keyhole status --flush-secrets): %w",
		l.deniedUntil.Format(time.TimeOnly), err)
	return l.denied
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
	// "invalid" is permanent only when it is about what the caller asked
	// for. A client that 1Password's lock invalidated fails every call with a
	// short "invalid ..." error naming none of these, and a new client works.
	if strings.Contains(msg, "invalid") {
		for _, m := range referenceTerms {
			if strings.Contains(msg, m) {
				return true
			}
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
	// referenceTerms make an "invalid" error permanent.
	referenceTerms   = []string{"reference", "secret", "item", "vault", "field", "environment", "variable", "section"}
	permanentMarkers = []string{"no item matched", "no vault matched", "not found", "cannot be found", "could not be found", "does not exist", "doesn't exist", "no such", "not prefixed", "more than one", "duplicate variable"}
)

type opProvider struct {
	do    func(context.Context, callFunc) (any, error)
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
	v, err := p.do(ctx, func(ctx context.Context, api opAPI) (any, error) {
		return api.Resolve(ctx, ref)
	})
	if err != nil {
		return secrets.Value{}, fmt.Errorf("1password: %w", err) // the Resolver names ref
	}
	return secrets.NewValue(v.(string)), nil
}

type envProvider struct {
	do    func(context.Context, callFunc) (any, error)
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
	v, err := p.do(ctx, func(ctx context.Context, api opAPI) (any, error) {
		return api.EnvGetSecret(ctx, env, name)
	})
	if err != nil {
		return secrets.Value{}, fmt.Errorf("1password: %w", err) // the Resolver names path
	}
	return secrets.NewValue(v.(string)), nil
}

// ResolveSet returns every variable of the Environment ref.
func (p *envProvider) ResolveSet(ctx context.Context, ref string) (map[string]secrets.Value, error) {
	ctx = withScheme(ctx, p.Scheme())
	v, err := p.do(ctx, func(ctx context.Context, api opAPI) (any, error) {
		return api.EnvListSecrets(ctx, ref)
	})
	if err != nil {
		return nil, fmt.Errorf("1password: %w", err) // the Resolver names ref
	}
	m := v.(map[string]string)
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

func sharedLazy(cfg config.OnePasswordConfig, wait time.Duration) *lazy {
	sharedMu.Lock()
	defer sharedMu.Unlock()
	if shared == nil || sharedCfg != cfg {
		shared, sharedCfg = newLazy(cfg, newSDKClient), cfg
	}
	shared.mu.Lock()
	shared.wait = wait
	shared.mu.Unlock()
	return shared
}

func opFactory(cfg config.Config) (secrets.Provider, error) {
	if !cfg.Providers.OnePassword.Enabled {
		return nil, nil
	}
	l := sharedLazy(cfg.Providers.OnePassword, time.Duration(cfg.Timeouts.Approval))
	return &opProvider{do: l.do, flush: l.forgetDenial}, nil
}

func envFactory(cfg config.Config) (secrets.Provider, error) {
	if !cfg.Providers.OnePassword.Enabled {
		return nil, nil
	}
	l := sharedLazy(cfg.Providers.OnePassword, time.Duration(cfg.Timeouts.Approval))
	return &envProvider{do: l.do, flush: l.forgetDenial}, nil
}

func init() {
	secrets.Register("op", opFactory)
	secrets.Register("op-env", envFactory)
}
