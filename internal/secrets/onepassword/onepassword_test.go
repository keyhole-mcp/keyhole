package onepassword

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mahe-fi/keyhole/internal/config"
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

func staticGet(api opAPI) func(context.Context) (opAPI, error) {
	return func(context.Context) (opAPI, error) { return api, nil }
}

func TestOpResolve(t *testing.T) {
	api := &fakeAPI{refs: map[string]string{"op://V/I/f": "s3cret"}}
	p := &opProvider{get: staticGet(api)}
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
	p := &envProvider{get: staticGet(api)}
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
	p := &envProvider{get: staticGet(api)}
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
	_ = &opProvider{get: l.get}
	_ = &envProvider{get: l.get}
	if created != 0 {
		t.Fatal("constructing providers must not create a client")
	}
	p := &opProvider{get: l.get}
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
	l1 := sharedLazy(a)
	if l2 := sharedLazy(a); l2 != l1 {
		t.Fatal("equal config must share the same lazy client")
	}
	if l3 := sharedLazy(b); l3 == l1 {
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
