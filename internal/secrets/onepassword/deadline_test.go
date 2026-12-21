package onepassword

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/keyhole-mcp/keyhole/internal/config"
	"github.com/keyhole-mcp/keyhole/internal/secrets"
)

// blockingMk returns a client constructor whose first call blocks until
// release is closed (1Password's prompt stays open), then returns result's
// client or error; later calls succeed at once. started is closed when the
// first call begins.
func blockingMk(result func() (opAPI, error)) (mk clientFunc, started, release chan struct{}, n *atomic.Int32) {
	started, release, n = make(chan struct{}), make(chan struct{}), &atomic.Int32{}
	mk = func(context.Context, config.OnePasswordConfig, string) (opAPI, error) {
		if n.Add(1) == 1 {
			close(started)
			<-release
			return result()
		}
		return &fakeAPI{}, nil
	}
	return mk, started, release, n
}

// quietLazy is a lazy with the given auth whose log lines are discarded.
func quietLazy(auth string, mk clientFunc) *lazy {
	l := newLazy(config.OnePasswordConfig{Auth: auth}, mk)
	l.log = slog.New(slog.DiscardHandler)
	return l
}

func okClient() (opAPI, error) { return &fakeAPI{}, nil }

// within fails the test unless f returns within d, and returns f's error.
func within(t *testing.T, d time.Duration, f func() error) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- f() }()
	select {
	case err := <-done:
		return err
	case <-time.After(d):
		t.Fatalf("still waiting after %v", d)
		return nil
	}
}

func get(l *lazy, ctx context.Context) func() error {
	return func() error { _, err := l.get(ctx); return err }
}

// TestCallerStopsWaitingAtDeadline: a caller whose 1Password call does not
// return (an unanswered prompt; the SDK ignores the context) gives up after
// the approval timeout with an error telling the user to answer the prompt.
func TestCallerStopsWaitingAtDeadline(t *testing.T) {
	mk, _, release, _ := blockingMk(okClient)
	defer close(release)
	l := quietLazy("desktop", mk)
	l.wait = 50 * time.Millisecond
	err := within(t, 2*time.Second, get(l, context.Background()))
	if err == nil || !strings.Contains(err.Error(), "did not answer within") {
		t.Fatalf("error = %v, want the no-answer error", err)
	}
}

// TestCancelledCallerReturnsAtOnce: a caller whose request is cancelled
// while its call blocks returns its context error without waiting for
// 1Password.
func TestCancelledCallerReturnsAtOnce(t *testing.T) {
	mk, started, release, _ := blockingMk(okClient)
	defer close(release)
	l := quietLazy("desktop", mk)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { <-started; cancel() }()
	err := within(t, 2*time.Second, get(l, ctx))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
}

// TestAbandonedCallFailsOthersFast: while an abandoned call still holds
// 1Password, every other lookup fails at once and opens no second prompt.
func TestAbandonedCallFailsOthersFast(t *testing.T) {
	mk, _, release, n := blockingMk(okClient)
	defer close(release)
	l := quietLazy("desktop", mk)
	l.wait = 30 * time.Millisecond
	_ = within(t, 2*time.Second, get(l, context.Background()))
	l.wait = time.Hour
	err := within(t, time.Second, get(l, context.Background()))
	if err == nil || !strings.Contains(err.Error(), "waiting for an answer to an earlier prompt") {
		t.Fatalf("error = %v, want the waiting error", err)
	}
	if n.Load() != 1 {
		t.Fatalf("client created %d times, want 1", n.Load())
	}
}

// TestWaitersFailWhenRunningCallIsAbandoned: lookups queued behind a call
// stop waiting as soon as that call is abandoned, not at their own deadline.
func TestWaitersFailWhenRunningCallIsAbandoned(t *testing.T) {
	mk, started, release, _ := blockingMk(okClient)
	defer close(release)
	l := quietLazy("desktop", mk)
	first, cancelFirst := context.WithCancel(context.Background())
	go func() { _, _ = l.get(first) }()
	<-started
	errs := make(chan error, 1)
	go func() { _, err := l.get(context.Background()); errs <- err }()
	time.Sleep(20 * time.Millisecond) // the waiter queues behind the call
	cancelFirst()                     // the first caller gives up: its call is abandoned
	select {
	case err := <-errs:
		if err == nil || !strings.Contains(err.Error(), "waiting for an answer to an earlier prompt") {
			t.Fatalf("waiter error = %v, want the waiting error", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("waiter still waiting after the call was abandoned")
	}
}

// TestLateClientIsCached: a client whose creation finished after its caller
// gave up is kept, so the user's late approval is not wasted.
func TestLateClientIsCached(t *testing.T) {
	mk, _, release, n := blockingMk(okClient)
	l := quietLazy("desktop", mk)
	l.wait = 30 * time.Millisecond
	_ = within(t, 2*time.Second, get(l, context.Background()))
	close(release) // the user approves late
	l.wait = time.Second
	waitFor(t, func() bool { return get(l, context.Background())() == nil })
	if n.Load() != 1 {
		t.Fatalf("client created %d times, want 1 (the late one)", n.Load())
	}
}

// TestLateDenialStartsCooldown: a denial answered after the caller gave up
// is remembered as if on time.
func TestLateDenialStartsCooldown(t *testing.T) {
	mk, _, release, n := blockingMk(func() (opAPI, error) { return nil, errors.New(sdkDenial) })
	l := quietLazy("desktop", mk)
	l.wait = 30 * time.Millisecond
	_ = within(t, 2*time.Second, get(l, context.Background()))
	close(release) // the user denies late
	var err error
	waitFor(t, func() bool {
		err = get(l, context.Background())()
		return err == nil || !strings.Contains(err.Error(), "waiting for an answer")
	})
	if err == nil || !strings.Contains(err.Error(), "authorization was denied") {
		t.Fatalf("error = %v, want the denial", err)
	}
	if n.Load() != 1 {
		t.Fatalf("client created %d times, want 1", n.Load())
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	for range 200 {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition not met within 2s")
}

// concAPI records how many of its calls run at the same time.
type concAPI struct {
	cur, max atomic.Int32
	ctxs     chan context.Context
}

func (c *concAPI) call(ctx context.Context) {
	if c.ctxs != nil {
		select {
		case c.ctxs <- ctx:
		default:
		}
	}
	v := c.cur.Add(1)
	for {
		m := c.max.Load()
		if v <= m || c.max.CompareAndSwap(m, v) {
			break
		}
	}
	time.Sleep(5 * time.Millisecond)
	c.cur.Add(-1)
}
func (c *concAPI) Resolve(ctx context.Context, _ string) (string, error) {
	c.call(ctx)
	return "v", nil
}
func (c *concAPI) EnvGetSecret(ctx context.Context, _, _ string) (string, error) {
	c.call(ctx)
	return "v", nil
}
func (c *concAPI) EnvListSecrets(ctx context.Context, _ string) (map[string]string, error) {
	c.call(ctx)
	return map[string]string{}, nil
}

func concurrentResolves(l *lazy) {
	var wg sync.WaitGroup
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = (&opProvider{do: l.do}).Resolve(context.Background(), "op://V/I/f")
		}()
	}
	wg.Wait()
}

// TestDesktopCallsRunOneAtATime: with desktop auth any call may prompt (the
// SDK re-authorizes inside a call), so calls never overlap.
func TestDesktopCallsRunOneAtATime(t *testing.T) {
	api := &concAPI{}
	mk, _ := seqClients(api)
	l := quietLazy("desktop", mk)
	concurrentResolves(l)
	if m := api.max.Load(); m != 1 {
		t.Fatalf("%d desktop calls overlapped, want 1", m)
	}
}

// TestServiceAccountCallsBounded: service-account calls, which never prompt
// and honour their context, run concurrently, each with the approval
// timeout as its deadline.
func TestServiceAccountCallsBounded(t *testing.T) {
	withTokenLookup(t, func(context.Context, string) (string, error) { return "tok", nil })
	api := &concAPI{ctxs: make(chan context.Context, 1)}
	mk, n := seqClients(api)
	l := quietLazy("service-account", mk)
	l.wait = time.Minute
	concurrentResolves(l)
	if m := api.max.Load(); m < 2 {
		t.Fatalf("service-account calls overlapped at most %d times, want concurrency", m)
	}
	if n.Load() != 1 {
		t.Fatalf("client created %d times, want 1", n.Load())
	}
	dl, ok := (<-api.ctxs).Deadline()
	if !ok || time.Until(dl) > time.Minute {
		t.Fatalf("call deadline = %v (set %v), want at most the approval timeout", dl, ok)
	}
}

// TestDenialDuringCallStartsCooldown: a call can prompt when 1Password's
// authorization has lapsed; the user's Deny drops the client and starts the
// cooldown, like a denied creation.
func TestDenialDuringCallStartsCooldown(t *testing.T) {
	denying := &errAPI{err: errors.New(sdkDenial)}
	mk, n := seqClients(denying, &fakeAPI{refs: map[string]string{"op://V/I/f": "v"}})
	l := quietLazy("desktop", mk)
	p := &opProvider{do: l.do}
	_, err := p.Resolve(context.Background(), "op://V/I/f")
	if err == nil || !strings.Contains(err.Error(), "authorization was denied") {
		t.Fatalf("error = %v, want the denial", err)
	}
	if _, err := p.Resolve(context.Background(), "op://V/I/f"); err == nil || !strings.Contains(err.Error(), "authorization was denied") {
		t.Fatalf("second error = %v, want the remembered denial", err)
	}
	if denying.calls.Load() != 1 || n.Load() != 1 {
		t.Fatalf("calls %d, creations %d; want 1 and 1", denying.calls.Load(), n.Load())
	}
	l.forgetDenial()
	if _, err := p.Resolve(context.Background(), "op://V/I/f"); err != nil {
		t.Fatalf("after flush: %v", err)
	}
	if n.Load() != 2 {
		t.Fatalf("creations %d, want 2 (the denied client was dropped)", n.Load())
	}
}

// TestClientBrokenByLockIsReplaced: after 1Password locks, the old client's
// calls fail with a short "invalid client id"-like error even once the user
// unlocks; keyhole replaces the client instead of keeping it.
func TestClientBrokenByLockIsReplaced(t *testing.T) {
	broken := &errAPI{err: errors.New("invalid client id")}
	mk, n := seqClients(broken, &fakeAPI{refs: map[string]string{"op://V/I/f": "v"}})
	l := quietLazy("desktop", mk)
	v, err := (&opProvider{do: l.do}).Resolve(context.Background(), "op://V/I/f")
	if err != nil || v.Reveal() != "v" {
		t.Fatalf("Resolve = %v, want the value from a new client", err)
	}
	if n.Load() != 2 {
		t.Fatalf("client created %d times, want 2", n.Load())
	}
}

// TestFactoryUsesApprovalTimeout: both providers wait at most
// timeouts.approval for 1Password.
func TestFactoryUsesApprovalTimeout(t *testing.T) {
	for _, factory := range []func(config.Config) (secrets.Provider, error){opFactory, envFactory} {
		var cfg config.Config
		cfg.Providers.OnePassword = config.OnePasswordConfig{Enabled: true, Auth: "desktop", Account: "deadline-test"}
		cfg.Timeouts.Approval = config.Duration(17 * time.Second)
		if _, err := factory(cfg); err != nil {
			t.Fatal(err)
		}
		sharedMu.Lock()
		l := shared
		sharedMu.Unlock()
		if got := l.currentWait(); got != 17*time.Second {
			t.Fatalf("wait = %v, want 17s", got)
		}
		l.mu.Lock()
		l.wait = 0 // the next factory must set it again
		l.mu.Unlock()
	}
}

// TestItemAccessDeniedIsNotADenial: a call that fails because an item or
// vault is not accessible is not the user's answer to an authorization
// prompt, so it starts no cooldown for every other lookup.
func TestItemAccessDeniedIsNotADenial(t *testing.T) {
	api := &errAPI{err: errors.New("error resolving secret reference: access denied to the item")}
	mk, _ := seqClients(api)
	l := quietLazy("desktop", mk)
	p := &opProvider{do: l.do}
	for range 2 {
		_, err := p.Resolve(context.Background(), "op://V/I/f")
		if err == nil || strings.Contains(err.Error(), "authorization was denied") {
			t.Fatalf("error = %v, want the item error, not a denial", err)
		}
	}
	if api.calls.Load() != 2 {
		t.Fatalf("%d calls reached 1Password, want 2 (no cooldown)", api.calls.Load())
	}
}

// TestCancelledCallersLateDenialStartsCooldown: a denial answered after the
// request was cancelled is still the user's answer.
func TestCancelledCallersLateDenialStartsCooldown(t *testing.T) {
	mk, started, release, n := blockingMk(func() (opAPI, error) { return nil, errors.New(sdkDenial) })
	l := quietLazy("desktop", mk)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { <-started; cancel() }()
	if err := within(t, 2*time.Second, get(l, ctx)); !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
	close(release) // the user denies after the request was cancelled
	var err error
	waitFor(t, func() bool {
		err = get(l, context.Background())()
		return err == nil || !strings.Contains(err.Error(), "waiting for an answer")
	})
	if err == nil || !strings.Contains(err.Error(), "authorization was denied") || n.Load() != 1 {
		t.Fatalf("error = %v after %d creations, want the denial after 1", err, n.Load())
	}
}

// TestIdleClientLogsPromptLine: 1Password's authorization lapses after 10
// idle minutes and the SDK then prompts inside the next call, so that call
// logs the prompt line too; a recently used client logs nothing.
func TestIdleClientLogsPromptLine(t *testing.T) {
	var fail atomic.Pointer[error]
	l, h, _ := promptLazy("desktop", &fail)
	clk := &testClock{t: time.Unix(1_000_000, 0)}
	l.now = clk.Now
	p := &opProvider{do: l.do}
	resolve := func() {
		t.Helper()
		if _, err := p.Resolve(context.Background(), "op://V/I/f"); err != nil {
			t.Fatal(err)
		}
	}
	resolve() // creation: one line
	clk.Advance(5 * time.Minute)
	resolve() // recently used: no line
	if got := len(h.records()); got != 1 {
		t.Fatalf("%d log lines after a recent call, want 1", got)
	}
	clk.Advance(idleReauth)
	resolve() // idle: the SDK may prompt again
	recs := h.records()
	if len(recs) != 2 || recs[1].Message != promptLogMessage || attrs(recs[1])["scheme"] != "op" {
		t.Fatalf("records = %v, want a second prompt line with scheme op", recs)
	}
}
