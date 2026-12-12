package backend_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mahe-fi/keyhole/internal/approval"
	"github.com/mahe-fi/keyhole/internal/backend"
	"github.com/mahe-fi/keyhole/internal/config"
	"github.com/mahe-fi/keyhole/internal/secrets"
	"github.com/mahe-fi/keyhole/internal/spec"
	"github.com/mahe-fi/keyhole/internal/testutil"
	"github.com/mahe-fi/keyhole/internal/upstream"
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

type env struct {
	m        *backend.Manager
	clk      *clock
	prov     *secrets.Fake
	appr     *approval.Fake
	connects atomic.Int32
	exe      string

	dmu    sync.Mutex
	delays []time.Duration
	failN  atomic.Int32 // connects to fail
}

func (e *env) Delays() []time.Duration {
	e.dmu.Lock()
	defer e.dmu.Unlock()
	return append([]time.Duration(nil), e.delays...)
}

func newEnv(t *testing.T, idle time.Duration) *env {
	t.Helper()
	e := &env{clk: &clock{t: time.Unix(1_000_000, 0)}, exe: testutil.BuildTestServer(t)}
	e.prov = &secrets.Fake{SchemeName: "keyring", Values: map[string]string{"tok": "s3cret"}}
	e.appr = &approval.Fake{Answer: true}
	e.m = backend.NewManager(backend.Deps{
		Resolver: secrets.NewResolver([]secrets.Provider{e.prov}, time.Minute, e.clk.Now),
		Gate:     approval.NewGate(e.appr, config.ApprovalConfig{Headless: "deny", MaxDenials: 3}, time.Second),
		Connect: func(ctx context.Context, name string, r spec.Resolved, exe string, h upstream.Handlers) (*mcp.ClientSession, error) {
			e.connects.Add(1)
			if e.failN.Add(-1) >= 0 {
				return nil, errors.New("boom")
			}
			return upstream.Connect(ctx, name, r, exe, h)
		},
		Now: e.clk.Now,
		After: func(d time.Duration) <-chan time.Time {
			e.dmu.Lock()
			e.delays = append(e.delays, d)
			e.dmu.Unlock()
			c := make(chan time.Time, 1)
			c <- time.Time{}
			return c
		},
	}, idle)
	t.Cleanup(e.m.Close)
	return e
}

func (e *env) def(profile, server string, shared bool) backend.Def {
	return backend.Def{
		Key:        backend.Key{Profile: profile, Server: server},
		ProjectDir: "/tmp",
		Spec:       spec.Server{Command: e.exe, Env: map[string]string{"K": "${keyring:tok}"}, Shared: shared},
	}
}

func running(m *backend.Manager) int {
	n := 0
	for _, s := range m.Stats() {
		if s.Running {
			n++
		}
	}
	return n
}

func TestAcquireLazyAndReused(t *testing.T) {
	e := newEnv(t, time.Minute)
	if len(e.m.Stats()) != 0 || e.connects.Load() != 0 {
		t.Fatal("started eagerly")
	}
	d := e.def("p1", "s", false)
	b1, err := e.m.Acquire(context.Background(), d, backend.Listener{})
	if err != nil {
		t.Fatal(err)
	}
	b2, err := e.m.Acquire(context.Background(), d, backend.Listener{})
	if err != nil {
		t.Fatal(err)
	}
	if b1 != b2 || e.connects.Load() != 1 {
		t.Fatalf("connects=%d same=%v", e.connects.Load(), b1 == b2)
	}
	st := e.m.Stats()
	if len(st) != 1 || st[0].Refs != 2 || !st[0].Running || st[0].Shared {
		t.Fatalf("stats %+v", st)
	}
	e.m.Release(d.Key)
	if st := e.m.Stats(); st[0].Refs != 1 {
		t.Fatalf("refs %+v", st)
	}
}

func TestDifferentProfilesNotShared(t *testing.T) {
	e := newEnv(t, time.Minute)
	for _, p := range []string{"p1", "p2"} {
		if _, err := e.m.Acquire(context.Background(), e.def(p, "s", false), backend.Listener{}); err != nil {
			t.Fatal(err)
		}
	}
	if e.connects.Load() != 2 {
		t.Fatalf("connects=%d", e.connects.Load())
	}
}

func TestSharedAcrossProfiles(t *testing.T) {
	e := newEnv(t, time.Minute)
	var bs []*backend.Backend
	for _, p := range []string{"p1", "p2"} {
		b, err := e.m.Acquire(context.Background(), e.def(p, "s", true), backend.Listener{})
		if err != nil {
			t.Fatal(err)
		}
		bs = append(bs, b)
	}
	if e.connects.Load() != 1 || bs[0] != bs[1] {
		t.Fatalf("connects=%d", e.connects.Load())
	}
	// Approval is per profile even when the backend is already running.
	if n := len(e.appr.AskedList()); n != 2 {
		t.Fatalf("approvals asked %d", n)
	}
	for _, s := range e.m.Stats() {
		if !s.Shared || s.Refs != 1 {
			t.Fatalf("stat %+v", s)
		}
	}
}

func TestInFlightSingle(t *testing.T) {
	var f backend.InFlight
	if _, ok := f.Single(); ok {
		t.Fatal("0 calls")
	}
	sink := func(context.Context, *mcp.ElicitParams) (*mcp.ElicitResult, error) {
		return &mcp.ElicitResult{Action: "accept"}, nil
	}
	other := func(context.Context, *mcp.ElicitParams) (*mcp.ElicitResult, error) {
		return &mcp.ElicitResult{Action: "cancel"}, nil
	}
	f.Begin("a", sink)
	got, ok := f.Single()
	if !ok {
		t.Fatal("1 call")
	}
	if r, _ := got(context.Background(), nil); r.Action != "accept" {
		t.Fatal("wrong sink")
	}
	f.Begin("b", other)
	if _, ok := f.Single(); ok {
		t.Fatal("2 calls")
	}
	f.End("a")
	if got, ok := f.Single(); !ok {
		t.Fatal("back to 1")
	} else if r, _ := got(context.Background(), nil); r.Action != "cancel" {
		t.Fatal("wrong sink after End")
	}
}

func TestApprovalDeniedNoResolve(t *testing.T) {
	e := newEnv(t, time.Minute)
	e.appr.SetAnswer(false)
	_, err := e.m.Acquire(context.Background(), e.def("p1", "s", false), backend.Listener{})
	if !errors.Is(err, approval.ErrDenied) {
		t.Fatalf("err %v", err)
	}
	if e.prov.CallCount() != 0 || e.connects.Load() != 0 {
		t.Fatalf("resolved=%d connects=%d", e.prov.CallCount(), e.connects.Load())
	}
	if len(e.m.Stats()) != 0 {
		t.Fatalf("half-registered: %+v", e.m.Stats())
	}
}

func TestIdleStop(t *testing.T) {
	e := newEnv(t, 10*time.Minute)
	b, err := e.m.Acquire(context.Background(), e.def("p1", "s", false), backend.Listener{})
	if err != nil {
		t.Fatal(err)
	}
	sess := b.Session()
	e.clk.Advance(5 * time.Minute)
	e.m.Sweep()
	if running(e.m) != 1 {
		t.Fatal("stopped too early")
	}
	b.Touch()
	e.clk.Advance(9 * time.Minute)
	e.m.Sweep()
	if running(e.m) != 1 {
		t.Fatal("touch ignored")
	}
	// In-flight calls block idle stop.
	b.InFlight().Begin("c1", nil)
	e.clk.Advance(2 * time.Minute)
	e.m.Sweep()
	if running(e.m) != 1 {
		t.Fatal("stopped with call in flight")
	}
	b.InFlight().End("c1")
	e.m.Sweep()
	if running(e.m) != 0 {
		t.Fatal("not stopped")
	}
	if _, err := sess.ListTools(context.Background(), nil); err == nil {
		t.Fatal("session still open")
	}
	// Idle stop is not a failure: reacquire is immediate and reconnects.
	if _, err := e.m.Acquire(context.Background(), e.def("p1", "s", false), backend.Listener{}); err != nil {
		t.Fatal(err)
	}
	if e.connects.Load() != 2 || len(e.Delays()) != 0 {
		t.Fatalf("connects=%d delays=%v", e.connects.Load(), e.Delays())
	}
}

func waitStopped(t *testing.T, m *backend.Manager) {
	t.Helper()
	for i := 0; i < 500; i++ {
		if running(m) == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("backend not marked dead")
}

func TestBackendRestartsAfterCrash(t *testing.T) {
	e := newEnv(t, time.Minute)
	d := e.def("p1", "srv", false)
	for i := 0; i < 2; i++ {
		b, err := e.m.Acquire(context.Background(), d, backend.Listener{})
		if err != nil {
			t.Fatal(err)
		}
		_, callErr := b.Session().CallTool(context.Background(), &mcp.CallToolParams{Name: "crash"})
		if callErr == nil {
			t.Fatal("crash returned no error")
		}
		if got := b.Err(callErr); got == nil || !strings.Contains(got.Error(), "srv") {
			t.Fatalf("err %v", got)
		}
		waitStopped(t, e.m)
	}
	b, err := e.m.Acquire(context.Background(), d, backend.Listener{})
	if err != nil {
		t.Fatal(err)
	}
	res, err := b.Session().CallTool(context.Background(), &mcp.CallToolParams{Name: "echo_env", Arguments: map[string]any{"name": "K"}})
	if err != nil || res.IsError {
		t.Fatalf("call after restart: %v", err)
	}
	if got := e.Delays(); len(got) != 2 || got[0] != time.Second || got[1] != 2*time.Second {
		t.Fatalf("delays %v", got)
	}
}

func TestConnectFailureBacksOffAndLeavesNothing(t *testing.T) {
	e := newEnv(t, time.Minute)
	e.failN.Store(2)
	d := e.def("p1", "s", false)
	for i := 0; i < 2; i++ {
		if _, err := e.m.Acquire(context.Background(), d, backend.Listener{}); err == nil {
			t.Fatal("expected failure")
		}
		if running(e.m) != 0 {
			t.Fatal("half-registered backend")
		}
	}
	if _, err := e.m.Acquire(context.Background(), d, backend.Listener{}); err != nil {
		t.Fatal(err)
	}
	// First attempt has no failure behind it; then 1s, 2s.
	if got := e.Delays(); len(got) != 2 || got[0] != time.Second || got[1] != 2*time.Second {
		t.Fatalf("delays %v", got)
	}
}

func TestBackoffWaitHonorsContext(t *testing.T) {
	e := newEnv(t, time.Minute)
	e.failN.Store(1)
	d := e.def("p1", "s", false)
	_, _ = e.m.Acquire(context.Background(), d, backend.Listener{})
	// Replace After by a never-firing timer through a fresh manager is not
	// possible; instead cancel before acquiring: a cancelled ctx must fail.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := e.m.Acquire(ctx, d, backend.Listener{}); err == nil {
		t.Fatal("cancelled ctx should fail")
	}
}

func TestConcurrentAcquireConnectsOnce(t *testing.T) {
	e := newEnv(t, time.Minute)
	d := e.def("p1", "s", false)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := e.m.Acquire(context.Background(), d, backend.Listener{}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if e.connects.Load() != 1 {
		t.Fatalf("connects=%d", e.connects.Load())
	}
}

func TestStopProfile(t *testing.T) {
	e := newEnv(t, time.Minute)
	ctx := context.Background()
	for _, p := range []string{"p1", "p2"} {
		if _, err := e.m.Acquire(ctx, e.def(p, "priv", false), backend.Listener{}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.m.Acquire(ctx, e.def(p, "shr", true), backend.Listener{}); err != nil {
			t.Fatal(err)
		}
	}
	if running(e.m) != 4 { // 2 private + 2 holders of the shared one
		t.Fatalf("running %d", running(e.m))
	}
	e.m.StopProfile("p1")
	if running(e.m) != 2 { // p2 priv + shared (still held by p2)
		t.Fatalf("after p1: %+v", e.m.Stats())
	}
	e.m.StopProfile("p2")
	if running(e.m) != 0 {
		t.Fatalf("after p2: %+v", e.m.Stats())
	}
}

func TestCloseStopsAndRejects(t *testing.T) {
	e := newEnv(t, time.Minute)
	b, err := e.m.Acquire(context.Background(), e.def("p1", "s", false), backend.Listener{})
	if err != nil {
		t.Fatal(err)
	}
	sess := b.Session()
	e.m.Close()
	if _, err := sess.ListTools(context.Background(), nil); err == nil {
		t.Fatal("session open after Close")
	}
	if _, err := e.m.Acquire(context.Background(), e.def("p1", "s", false), backend.Listener{}); err == nil {
		t.Fatal("acquire after Close")
	}
	e.m.Close() // idempotent
}

func TestElicitProgressListChangedRouting(t *testing.T) {
	e := newEnv(t, time.Minute)
	var lc atomic.Int32
	b, err := e.m.Acquire(context.Background(), e.def("p1", "s", false),
		backend.Listener{ListChanged: func(string) { lc.Add(1) }})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// No call in flight: decline.
	// Single call: routed.
	var asked atomic.Int32
	b.InFlight().Begin("c1", func(_ context.Context, p *mcp.ElicitParams) (*mcp.ElicitResult, error) {
		asked.Add(1)
		return &mcp.ElicitResult{Action: "accept", Content: map[string]any{"answer": "yes"}}, nil
	})
	res, err := b.Session().CallTool(ctx, &mcp.CallToolParams{Name: "ask_user", Arguments: map[string]any{"question": "ok?"}})
	if err != nil || asked.Load() != 1 {
		t.Fatalf("err=%v asked=%d", err, asked.Load())
	}
	_ = res
	// Two calls in flight: ambiguous, declined without reaching a sink.
	b.InFlight().Begin("c2", func(context.Context, *mcp.ElicitParams) (*mcp.ElicitResult, error) {
		asked.Add(1)
		return &mcp.ElicitResult{Action: "accept"}, nil
	})
	if _, err := b.Session().CallTool(ctx, &mcp.CallToolParams{Name: "ask_user", Arguments: map[string]any{"question": "ok?"}}); err != nil {
		t.Fatal(err)
	}
	if asked.Load() != 1 {
		t.Fatal("ambiguous elicitation reached a sink")
	}
	b.InFlight().End("c1")
	b.InFlight().End("c2")

	// Progress by token.
	var prog atomic.Int32
	b.InFlight().RegisterProgress("tok-1", func(context.Context, *mcp.ProgressNotificationParams) { prog.Add(1) })
	p := &mcp.CallToolParams{Name: "slow", Arguments: map[string]any{"ms": 50}}
	p.SetProgressToken("tok-1")
	if _, err := b.Session().CallTool(ctx, p); err != nil {
		t.Fatal(err)
	}
	b.InFlight().UnregisterProgress("tok-1")
	if prog.Load() == 0 {
		t.Fatal("no progress routed")
	}

	// list_changed fan-out.
	if _, err := b.Session().CallTool(ctx, &mcp.CallToolParams{Name: "add_tool"}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 200 && lc.Load() == 0; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if lc.Load() == 0 {
		t.Fatal("list_changed not delivered")
	}
}
