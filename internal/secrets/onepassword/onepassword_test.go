package onepassword

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/1password/onepassword-sdk-go"

	"github.com/keyhole-mcp/keyhole/internal/config"
	"github.com/keyhole-mcp/keyhole/internal/secrets"
	"github.com/keyhole-mcp/keyhole/internal/subst"
)

type fakeAPI struct {
	mu       sync.Mutex
	refs     map[string]string
	envs     map[string]map[string]string
	gotEnv   string
	gotName  string
	gotList  string
	gotRef   string
	apiCalls int
}

func (f *fakeAPI) Resolve(_ context.Context, ref string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.apiCalls++
	f.gotRef = ref
	v, ok := f.refs[ref]
	if !ok {
		return "", errors.New("no such ref")
	}
	return v, nil
}

func (f *fakeAPI) EnvGetSecret(_ context.Context, env, name string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.apiCalls++
	f.gotEnv, f.gotName = env, name
	return f.envs[env][name], nil
}

func (f *fakeAPI) EnvListSecrets(_ context.Context, env string) (map[string]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.apiCalls++
	f.gotList = env
	return f.envs[env], nil
}

func staticDo(api opAPI) func(context.Context, callFunc) (any, error) {
	return func(ctx context.Context, f callFunc) (any, error) { return f(ctx, api) }
}

func TestOpResolve(t *testing.T) {
	api := &fakeAPI{refs: map[string]string{"op://V/I/f": "s3cret"}}
	p := &opProvider{do: staticDo(api)}
	if p.Scheme() != "op" {
		t.Fatalf("scheme = %q", p.Scheme())
	}
	v, err := p.Resolve(context.Background(), "op://V/I/f")
	if err != nil {
		t.Fatal(err)
	}
	if v.Reveal() != "s3cret" {
		t.Fatal("wrong value")
	}
}

func TestOpEnvSplitLastSlash(t *testing.T) {
	api := &fakeAPI{envs: map[string]map[string]string{"team/dev": {"TOKEN": "abc"}}}
	p := &envProvider{do: staticDo(api)}
	if p.Scheme() != "op-env" {
		t.Fatalf("scheme = %q", p.Scheme())
	}
	v, err := p.Resolve(context.Background(), "team/dev/TOKEN")
	if err != nil {
		t.Fatal(err)
	}
	if api.gotEnv != "team/dev" || api.gotName != "TOKEN" {
		t.Fatalf("env=%q name=%q", api.gotEnv, api.gotName)
	}
	if v.Reveal() != "abc" {
		t.Fatal("wrong value")
	}
	for _, bad := range []string{"noslash", "/X", "env/"} {
		if _, err := p.Resolve(context.Background(), bad); err == nil {
			t.Errorf("Resolve(%q): want error", bad)
		}
	}
}

func TestOpEnvResolveSet(t *testing.T) {
	api := &fakeAPI{envs: map[string]map[string]string{"dev": {"A": "1", "B": "2"}}}
	p := &envProvider{do: staticDo(api)}
	set, err := p.ResolveSet(context.Background(), "dev")
	if err != nil {
		t.Fatal(err)
	}
	if len(set) != 2 || set["A"].Reveal() != "1" || set["B"].Reveal() != "2" {
		t.Fatalf("unexpected set with %d entries", len(set))
	}
	if api.gotList != "dev" {
		t.Fatalf("listed %q", api.gotList)
	}
}

func withTokenLookup(t *testing.T, f func(context.Context, string) (string, error)) {
	t.Helper()
	old := TokenLookup
	TokenLookup = f
	t.Cleanup(func() { TokenLookup = old })
}

func TestServiceAccountTokenFromKeyring(t *testing.T) {
	var gotAccount string
	lookupErr := errors.New("keyring locked")
	withTokenLookup(t, func(_ context.Context, account string) (string, error) {
		gotAccount = account
		return "", lookupErr
	})
	cfg := config.OnePasswordConfig{Enabled: true, Auth: "service-account", ServiceAccountTokenKeyringAccount: "op-sa"}
	l := newLazy(cfg, func(context.Context, config.OnePasswordConfig, string) (opAPI, error) {
		t.Fatal("client must not be built when token lookup fails")
		return nil, nil
	})
	_, err := l.get(context.Background())
	if !errors.Is(err, lookupErr) {
		t.Fatalf("err = %v, want lookup error", err)
	}
	if gotAccount != "op-sa" {
		t.Fatalf("account = %q", gotAccount)
	}
}

func TestServiceAccountTokenPassedToClient(t *testing.T) {
	withTokenLookup(t, func(context.Context, string) (string, error) { return "tok", nil })
	var gotTok string
	cfg := config.OnePasswordConfig{Enabled: true, Auth: "service-account", ServiceAccountTokenKeyringAccount: "a"}
	l := newLazy(cfg, func(_ context.Context, _ config.OnePasswordConfig, tok string) (opAPI, error) {
		gotTok = tok
		return &fakeAPI{}, nil
	})
	if _, err := l.get(context.Background()); err != nil {
		t.Fatal(err)
	}
	if gotTok != "tok" {
		t.Fatal("token not passed to client constructor")
	}
}

func TestLazyClient(t *testing.T) {
	created := 0
	cfg := config.OnePasswordConfig{Enabled: true, Auth: "desktop", Account: "acme"}
	l := newLazy(cfg, func(context.Context, config.OnePasswordConfig, string) (opAPI, error) {
		created++
		return &fakeAPI{refs: map[string]string{"op://a/b/c": "v"}}, nil
	})
	_ = &opProvider{do: l.do}
	_ = &envProvider{do: l.do}
	if created != 0 {
		t.Fatal("constructing providers must not create a client")
	}
	p := &opProvider{do: l.do}
	for range 2 {
		if _, err := p.Resolve(context.Background(), "op://a/b/c"); err != nil {
			t.Fatal(err)
		}
	}
	if created != 1 {
		t.Fatalf("client created %d times, want 1", created)
	}
}

func TestLazyClientRetriesAfterFailure(t *testing.T) {
	n := 0
	l := newLazy(config.OnePasswordConfig{Auth: "desktop"}, func(context.Context, config.OnePasswordConfig, string) (opAPI, error) {
		n++
		if n == 1 {
			return nil, errors.New("1Password locked")
		}
		return &fakeAPI{}, nil
	})
	if _, err := l.get(context.Background()); err == nil {
		t.Fatal("first call should fail")
	}
	if _, err := l.get(context.Background()); err != nil {
		t.Fatalf("second call should retry and succeed: %v", err)
	}
	if n != 2 {
		t.Fatalf("constructor called %d times", n)
	}
}

func TestFactoriesDisabled(t *testing.T) {
	cfg := config.Config{}
	for name, f := range map[string]func(config.Config) (any, error){
		"op":     func(c config.Config) (any, error) { return opFactory(c) },
		"op-env": func(c config.Config) (any, error) { return envFactory(c) },
	} {
		p, err := f(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if p != nil {
			t.Errorf("%s: want nil provider when disabled", name)
		}
	}
}

func TestFactoriesEnabled(t *testing.T) {
	cfg := config.Config{}
	cfg.Providers.OnePassword.Enabled = true
	p, err := opFactory(cfg)
	if err != nil || p == nil || p.Scheme() != "op" {
		t.Fatalf("op factory: %v %v", p, err)
	}
	e, err := envFactory(cfg)
	if err != nil || e == nil || e.Scheme() != "op-env" {
		t.Fatalf("op-env factory: %v %v", e, err)
	}
}

func TestSharedLazyPerConfig(t *testing.T) {
	a := config.OnePasswordConfig{Enabled: true, Auth: "desktop", Account: "one"}
	b := config.OnePasswordConfig{Enabled: true, Auth: "desktop", Account: "two"}
	l1 := sharedLazy(a, time.Minute)
	if l2 := sharedLazy(a, time.Minute); l2 != l1 {
		t.Fatal("equal config must share the same lazy client")
	}
	if l3 := sharedLazy(b, time.Minute); l3 == l1 {
		t.Fatal("changed config must create a new lazy client")
	}
}

func TestLazyConcurrentFirstGet(t *testing.T) {
	var n atomic.Int32
	l := newLazy(config.OnePasswordConfig{Auth: "desktop"}, func(context.Context, config.OnePasswordConfig, string) (opAPI, error) {
		n.Add(1)
		time.Sleep(10 * time.Millisecond)
		return &fakeAPI{}, nil
	})
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := l.get(context.Background()); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if n.Load() != 1 {
		t.Fatalf("constructor ran %d times, want 1", n.Load())
	}
}

// errAPI fails every call with err (when set) and counts calls.
type errAPI struct {
	err   error
	calls atomic.Int32
	wait  chan struct{} // when set, calls block until it is closed
}

func (e *errAPI) call() error {
	e.calls.Add(1)
	if e.wait != nil {
		<-e.wait
	}
	return e.err
}

func (e *errAPI) Resolve(context.Context, string) (string, error) {
	if err := e.call(); err != nil {
		return "", err
	}
	return "v", nil
}

func (e *errAPI) EnvGetSecret(context.Context, string, string) (string, error) {
	if err := e.call(); err != nil {
		return "", err
	}
	return "v", nil
}

func (e *errAPI) EnvListSecrets(context.Context, string) (map[string]string, error) {
	if err := e.call(); err != nil {
		return nil, err
	}
	return map[string]string{"K": "v"}, nil
}

// seqClients returns a constructor handing out apis in order (the last one
// repeats) and a counter of constructor calls.
func seqClients(apis ...opAPI) (clientFunc, *atomic.Int32) {
	var n atomic.Int32
	return func(context.Context, config.OnePasswordConfig, string) (opAPI, error) {
		i := int(n.Add(1)) - 1
		if i >= len(apis) {
			i = len(apis) - 1
		}
		return apis[i], nil
	}, &n
}

var (
	errDropped  = errors.New("connection was unexpectedly dropped by the desktop app. Make sure the desktop app is running and Settings > Developer > Integrate with other apps is enabled, or contact 1Password support")
	errNotFound = errors.New("error resolving secret reference: no item matched the secret reference query")
)

func TestRecreateClientAfterConnectionError(t *testing.T) {
	ctx := context.Background()
	calls := map[string]func(l *lazy) error{
		"op": func(l *lazy) error {
			_, err := (&opProvider{do: l.do}).Resolve(ctx, "op://V/I/f")
			return err
		},
		"op-env": func(l *lazy) error {
			_, err := (&envProvider{do: l.do}).Resolve(ctx, "E/K")
			return err
		},
		"op-env set": func(l *lazy) error {
			_, err := (&envProvider{do: l.do}).ResolveSet(ctx, "E")
			return err
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			broken, good := &errAPI{err: errDropped}, &errAPI{}
			mk, n := seqClients(broken, good)
			l := newLazy(config.OnePasswordConfig{Auth: "desktop"}, mk)
			if err := call(l); err != nil {
				t.Fatalf("retry with a new client should succeed: %v", err)
			}
			if n.Load() != 2 {
				t.Fatalf("constructor called %d times, want 2", n.Load())
			}
			if err := call(l); err != nil || n.Load() != 2 {
				t.Fatalf("new client should be kept: err=%v created=%d", err, n.Load())
			}
		})
	}
}

func TestKeepClientAfterNotFound(t *testing.T) {
	for _, e := range []error{
		errNotFound,
		errors.New("secret reference has invalid format"),
		errors.New("the specified field cannot be found within the item"),
	} {
		api := &errAPI{err: e}
		mk, n := seqClients(api)
		l := newLazy(config.OnePasswordConfig{Auth: "desktop"}, mk)
		p := &opProvider{do: l.do}
		for range 2 {
			if _, err := p.Resolve(context.Background(), "op://V/I/f"); err == nil {
				t.Fatalf("%v: want an error", e)
			}
		}
		if n.Load() != 1 || api.calls.Load() != 2 {
			t.Fatalf("%v: created=%d calls=%d, want 1 and 2 (no retry)", e, n.Load(), api.calls.Load())
		}
	}
}

func TestRetryAlsoFails(t *testing.T) {
	a, b, c := &errAPI{err: errDropped}, &errAPI{err: errors.New("second failure")}, &errAPI{}
	mk, n := seqClients(a, b, c)
	l := newLazy(config.OnePasswordConfig{Auth: "desktop"}, mk)
	p := &opProvider{do: l.do}
	_, err := p.Resolve(context.Background(), "op://V/I/f")
	if err == nil || !strings.Contains(err.Error(), "second failure") {
		t.Fatalf("want the retry's error, got %v", err)
	}
	if n.Load() != 2 {
		t.Fatalf("created %d, want 2", n.Load())
	}
	if _, err := p.Resolve(context.Background(), "op://V/I/f"); err != nil {
		t.Fatalf("next call should create a new client: %v", err)
	}
	if n.Load() != 3 {
		t.Fatalf("created %d, want 3", n.Load())
	}
}

// TestConcurrentFailuresRecreateOnce: service-account calls run
// concurrently (desktop calls never overlap), and their concurrent failures
// on one client recreate it once.
func TestConcurrentFailuresRecreateOnce(t *testing.T) {
	withTokenLookup(t, func(context.Context, string) (string, error) { return "tok", nil })
	broken := &errAPI{err: errDropped, wait: make(chan struct{})}
	good := &errAPI{}
	mk, n := seqClients(broken, good)
	l := newLazy(config.OnePasswordConfig{Auth: "service-account"}, mk)
	p := &opProvider{do: l.do}
	const workers = 16
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := p.Resolve(context.Background(), "op://V/I/f"); err != nil {
				t.Error(err)
			}
		}()
	}
	for broken.calls.Load() < workers { // every worker is inside a call on broken
		time.Sleep(time.Millisecond)
	}
	close(broken.wait)
	wg.Wait()
	if n.Load() != 2 {
		t.Fatalf("constructor called %d times, want 2", n.Load())
	}
}

func TestPermanentError(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{errDropped, false},
		{errors.New("desktop app connection channel is closed. Make sure Settings > Developer > Integrate with other apps is enabled, or contact 1Password support"), false},
		{errors.New("an internal error occurred. Please contact 1Password support and mention the return code: -9"), false},
		{errors.New("something unexpected"), false},
		{context.DeadlineExceeded, false},
		{errNotFound, true},
		{errors.New("no vault matched the secret reference query"), true},
		{errors.New("secret reference is not prefixed with \"op://\""), true},
		{errors.New("invalid secret reference"), true},
		{errors.New("invalid field name"), true},
		// a client that 1Password's lock invalidated: a new client works
		{errors.New("invalid client id"), false},
		{errors.New("environment not found"), true},
		{errors.New(`duplicate variable "X"`), true},
		{context.Canceled, true},
		{fmt.Errorf("wrapped: %w", &sdk.RateLimitExceededError{}), true},
		{&sdk.DesktopSessionExpiredError{}, false},
		{&sdk.AuthExpiredError{}, false},
		{errors.New("1Password desktop application not found"), false},
		// the user answered 1Password's own prompt: never prompt again at once
		{errors.New("authorization denied by the user"), true},
		{errors.New("desktop app authorization was declined"), true},
		{errors.New("the user rejected the access request"), true},
		{errors.New("authorization prompt dismissed"), true},
		{errors.New("user cancelled the authorization"), true},
		// a socket or file permission error is not the user's answer
		{errors.New("dial unix /run/user/1000/1Password-BrowserSupport.sock: connect: permission denied"), false},
		{errors.New("open /home/u/.config/1Password/settings.json: permission denied"), false},
	} {
		if got := permanentError(tc.err); got != tc.want {
			t.Errorf("permanentError(%q) = %v, want %v", tc.err, got, tc.want)
		}
	}
}

func TestOpResolveErrorNamesRefOnce(t *testing.T) {
	p := &opProvider{do: staticDo(&fakeAPI{})}
	r := secrets.NewResolver([]secrets.Provider{p}, time.Minute, nil)
	ref, err := subst.Parse("${op://V/I/f}")
	if err != nil {
		t.Fatal(err)
	}
	_, err = r.Resolve(context.Background(), ref[0])
	if want := "resolve ${op://V/I/f}: 1password: no such ref"; err == nil || err.Error() != want {
		t.Fatalf("error\n got %v\nwant %s", err, want)
	}
}

// failingAPI fails every call with err.
type failingAPI struct{ err error }

func (f failingAPI) Resolve(context.Context, string) (string, error) { return "", f.err }
func (f failingAPI) EnvGetSecret(context.Context, string, string) (string, error) {
	return "", f.err
}
func (f failingAPI) EnvListSecrets(context.Context, string) (map[string]string, error) {
	return nil, f.err
}

func TestOpEnvErrorsNameRefOnce(t *testing.T) {
	p := &envProvider{do: staticDo(failingAPI{err: errors.New("boom")})}
	r := secrets.NewResolver([]secrets.Provider{p}, time.Minute, nil)
	for _, tc := range []struct{ in, want string }{
		{"${op-env:team/VAR}", "resolve ${op-env:team/VAR}: 1password: boom"},
		{"${op-env:team}", "resolve ${op-env:team}: 1password: op-env reference must be <environment>/<VAR>"},
	} {
		ref, err := subst.Parse(tc.in)
		if err != nil {
			t.Fatal(err)
		}
		_, err = r.Resolve(context.Background(), ref[0])
		if err == nil || err.Error() != tc.want {
			t.Errorf("error\n got %v\nwant %s", err, tc.want)
		}
	}
	_, err := r.ResolveSet(context.Background(), "op-env", "team")
	if want := "resolve set op-env:team: 1password: boom"; err == nil || err.Error() != want {
		t.Errorf("set error\n got %v\nwant %s", err, want)
	}
}
