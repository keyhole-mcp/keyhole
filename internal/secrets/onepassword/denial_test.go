package onepassword

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mahe-fi/keyhole/internal/config"
	"github.com/mahe-fi/keyhole/internal/secrets"
)

// sdkDenial is the error 1Password 8 (SDK client creation) returns when the
// user clicks Deny on its authorization prompt.
const sdkDenial = "error initializing client: An error occurred when processing SDK request: Error { msg: Denied authorization for SDK client, inner: None }"

type testClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *testClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *testClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// denyingLazy returns a lazy whose client creation fails with err until
// allow is set, counting creations.
func denyingLazy(err error) (*lazy, *testClock, *atomic.Int32, *atomic.Bool) {
	var n atomic.Int32
	var allow atomic.Bool
	clk := &testClock{t: time.Unix(1_000_000, 0)}
	l := newLazy(config.OnePasswordConfig{Auth: "desktop"}, func(context.Context, config.OnePasswordConfig, string) (opAPI, error) {
		n.Add(1)
		if allow.Load() {
			return &fakeAPI{}, nil
		}
		return nil, err
	})
	l.now = clk.Now
	return l, clk, &n, &allow
}

func TestDenialIsRememberedDuringCooldown(t *testing.T) {
	l, clk, n, _ := denyingLazy(errors.New(sdkDenial))
	ctx := context.Background()
	_, err1 := l.get(ctx)
	if err1 == nil {
		t.Fatal("want denial error")
	}
	for _, want := range []string{"1Password authorization was denied", "keyhole asks again after", "Denied authorization for SDK client"} {
		if !strings.Contains(err1.Error(), want) {
			t.Errorf("error %q lacks %q", err1, want)
		}
	}
	clk.Advance(denialCooldown - time.Second)
	_, err2 := l.get(ctx)
	if err2 == nil || err2.Error() != err1.Error() {
		t.Fatalf("within cooldown: got %v, want %v", err2, err1)
	}
	if n.Load() != 1 {
		t.Fatalf("client created %d times within the cooldown, want 1", n.Load())
	}
}

func TestDenialAsksAgainAfterCooldown(t *testing.T) {
	l, clk, n, allow := denyingLazy(errors.New(sdkDenial))
	ctx := context.Background()
	if _, err := l.get(ctx); err == nil {
		t.Fatal("want denial error")
	}
	clk.Advance(denialCooldown)
	allow.Store(true)
	if _, err := l.get(ctx); err != nil {
		t.Fatalf("after cooldown: %v", err)
	}
	if n.Load() != 2 {
		t.Fatalf("client created %d times, want 2", n.Load())
	}
}

func TestNonDenialCreationErrorNotCached(t *testing.T) {
	for _, msg := range []string{"1Password desktop app not running", "dial unix /run/user/1000/op.sock: connect: permission denied"} {
		l, _, n, _ := denyingLazy(errors.New(msg))
		for range 3 {
			if _, err := l.get(context.Background()); err == nil {
				t.Fatal("want error")
			}
		}
		if n.Load() != 3 {
			t.Errorf("%q: client created %d times, want 3 (not cached)", msg, n.Load())
		}
	}
}

func TestConcurrentCallsDuringDenialCreateNoClient(t *testing.T) {
	l, _, n, _ := denyingLazy(errors.New(sdkDenial))
	if _, err := l.get(context.Background()); err == nil {
		t.Fatal("want denial error")
	}
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := l.get(context.Background()); err == nil {
				t.Error("want denial error")
			}
		}()
	}
	wg.Wait()
	if n.Load() != 1 {
		t.Fatalf("client created %d times, want 1", n.Load())
	}
}

func TestConcurrentFirstCallsDeniedOnce(t *testing.T) {
	l, _, n, _ := denyingLazy(errors.New(sdkDenial))
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := l.get(context.Background()); err == nil {
				t.Error("want denial error")
			}
		}()
	}
	wg.Wait()
	if n.Load() != 1 {
		t.Fatalf("client created %d times, want 1 (one prompt)", n.Load())
	}
}

func TestFlushClearsDenial(t *testing.T) {
	l, _, n, allow := denyingLazy(errors.New(sdkDenial))
	if _, err := l.get(context.Background()); err == nil {
		t.Fatal("want denial error")
	}
	p := &opProvider{do: l.do, flush: l.forgetDenial}
	p.Flush()
	allow.Store(true)
	if _, err := l.get(context.Background()); err != nil {
		t.Fatalf("after flush: %v", err)
	}
	if n.Load() != 2 {
		t.Fatalf("client created %d times, want 2", n.Load())
	}
}

func TestFactoryProvidersFlushSharedDenial(t *testing.T) {
	cfg := config.Config{}
	cfg.Providers.OnePassword = config.OnePasswordConfig{Enabled: true, Auth: "desktop", Account: "flush-test"}
	for _, f := range []func(config.Config) (secrets.Provider, error){opFactory, envFactory} {
		p, err := f(cfg)
		if err != nil {
			t.Fatal(err)
		}
		l := sharedLazy(cfg.Providers.OnePassword)
		l.mu.Lock()
		l.denied, l.deniedUntil = errors.New("denied"), time.Now().Add(time.Hour)
		l.mu.Unlock()
		fl, ok := p.(secrets.Flusher)
		if !ok {
			t.Fatalf("%s provider does not implement secrets.Flusher", p.Scheme())
		}
		fl.Flush()
		l.mu.Lock()
		d := l.denied
		l.mu.Unlock()
		if d != nil {
			t.Fatalf("%s: Flush left the denial in place", p.Scheme())
		}
	}
}
