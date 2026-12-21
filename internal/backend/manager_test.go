package backend_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/keyhole-mcp/keyhole/internal/approval"
	"github.com/keyhole-mcp/keyhole/internal/backend"
	"github.com/keyhole-mcp/keyhole/internal/config"
	"github.com/keyhole-mcp/keyhole/internal/secrets"
	"github.com/keyhole-mcp/keyhole/internal/spec"
	"github.com/keyhole-mcp/keyhole/internal/testutil"
	"github.com/keyhole-mcp/keyhole/internal/upstream"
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

	dmu      sync.Mutex
	delays   []time.Duration
	failN    atomic.Int32           // connects to fail
	hang     atomic.Bool            // connects block until ctx is done
	stall    atomic.Bool            // After never fires
	onConn   atomic.Pointer[func()] // runs inside each connect, before it completes
	gate     *approval.Gate
	resolver *secrets.Resolver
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
	e.resolver = secrets.NewResolver([]secrets.Provider{e.prov}, time.Minute, e.clk.Now)
	e.gate = approval.NewGate(e.appr, config.ApprovalConfig{Headless: "deny", MaxDenials: 3}, time.Second)
	e.m = backend.NewManager(backend.Deps{
		Resolver: e.resolver,
		Gate:     e.gate,
		Connect: func(ctx context.Context, name string, r spec.Resolved, exe string, h upstream.Handlers) (*mcp.ClientSession, error) {
			e.connects.Add(1)
			if f := e.onConn.Load(); f != nil {
				(*f)()
			}
			if e.hang.Load() {
				<-ctx.Done()
				return nil, ctx.Err()
			}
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
			if !e.stall.Load() {
				c <- time.Time{}
			}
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

func TestNoRefsStdioNeedsApproval(t *testing.T) {
	e := newEnv(t, time.Minute)
	d := e.def("p1", "s", false)
	d.Spec.Env = nil
	e.appr.SetAnswer(false)
	_, err := e.m.Acquire(context.Background(), d, backend.Listener{})
	if !errors.Is(err, approval.ErrDenied) {
		t.Fatalf("err %v", err)
	}
	if e.connects.Load() != 0 || len(e.m.Stats()) != 0 {
		t.Fatalf("spawned: connects=%d", e.connects.Load())
	}
	e.appr.SetAnswer(true)
	if _, err := e.m.Acquire(context.Background(), d, backend.Listener{}); err != nil {
		t.Fatal(err)
	}
	e.m.Release(d.Key)
	if n := len(e.appr.AskedList()); n != 2 {
		t.Fatalf("asked %d", n)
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
		cctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_, callErr := b.Session().CallTool(cctx, &mcp.CallToolParams{Name: "crash"})
		cancel()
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
	if _, err := e.m.Acquire(context.Background(), d, backend.Listener{}); err == nil {
		t.Fatal("expected failure")
	}
	e.stall.Store(true)
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() {
		_, err := e.m.Acquire(ctx, d, backend.Listener{})
		errc <- err
	}()
	for i := 0; i < 500 && len(e.Delays()) == 0; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if len(e.Delays()) != 1 {
		t.Fatal("did not enter backoff wait")
	}
	cancel()
	select {
	case err := <-errc:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Acquire ignored cancellation")
	}
	if e.connects.Load() != 1 {
		t.Fatalf("connects=%d", e.connects.Load())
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

	// No call in flight: declined.
	res0, err := b.Session().CallTool(ctx, &mcp.CallToolParams{Name: "ask_user", Arguments: map[string]any{"question": "ok?"}})
	if err != nil {
		t.Fatal(err)
	}
	if tc, _ := res0.Content[0].(*mcp.TextContent); tc == nil || tc.Text != "declined" {
		t.Fatalf("zero in flight: %+v", res0.Content)
	}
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

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	for i := 0; i < 500; i++ {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition not met")
}

func TestBackendFormattingLeaksNoSecrets(t *testing.T) {
	e := newEnv(t, time.Minute)
	b, err := e.m.Acquire(context.Background(), e.def("p1", "s", false), backend.Listener{})
	if err != nil {
		t.Fatal(err)
	}
	var buf strings.Builder
	slog.New(slog.NewJSONHandler(&buf, nil)).Info("x", "b", b, "any", slog.AnyValue(b))
	j, _ := json.Marshal(b) //nolint:staticcheck // SA9005: asserts that marshaling leaks nothing
	for _, out := range []string{
		fmt.Sprintf("%v", b), fmt.Sprintf("%+v", b), fmt.Sprintf("%#v", b), buf.String(), string(j),
	} {
		if strings.Contains(out, "s3cret") {
			t.Fatalf("secret leaked: %.200s", out)
		}
	}
	if !strings.Contains(buf.String(), "s") {
		t.Fatal("no name logged")
	}
}

func TestSweepRetiresDiscardedSlot(t *testing.T) {
	e := newEnv(t, time.Minute)
	d := e.def("p1", "s", false)
	once := true
	e.m.SetAfterSlot(func() {
		if once {
			once = false
			e.clk.Advance(time.Hour)
			e.m.Sweep() // discards the fresh, still-unused slot
		}
	})
	b, err := e.m.Acquire(context.Background(), d, backend.Listener{})
	if err != nil {
		t.Fatal(err)
	}
	if st := e.m.Stats(); len(st) != 1 || !st[0].Running {
		t.Fatalf("backend not tracked: %+v", st)
	}
	sess := b.Session()
	e.m.Close()
	if _, err := sess.ListTools(context.Background(), nil); err == nil {
		t.Fatal("process outlived Close")
	}
}

func TestAcquireRacingCloseReturnsErrClosed(t *testing.T) {
	e := newEnv(t, time.Minute)
	e.m.SetAfterSlot(func() { e.m.Close() })
	_, err := e.m.Acquire(context.Background(), e.def("p1", "s", false), backend.Listener{})
	if !errors.Is(err, backend.ErrClosed) {
		t.Fatalf("err %v", err)
	}
}

func TestListenerSurvivesRelease(t *testing.T) {
	e := newEnv(t, time.Minute)
	var lc atomic.Int32
	d := e.def("p1", "s", false)
	b, err := e.m.Acquire(context.Background(), d, backend.Listener{ListChanged: func(string) { lc.Add(1) }})
	if err != nil {
		t.Fatal(err)
	}
	e.m.Release(d.Key)
	if _, err := b.Session().CallTool(context.Background(), &mcp.CallToolParams{Name: "add_tool"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return lc.Load() > 0 })
	// StopProfile removes it.
	e.m.StopProfile("p1")
}

func TestErrorsCarryOneServerPrefix(t *testing.T) {
	e := newEnv(t, time.Minute)
	ctx := context.Background()
	// Connect error that is already sanitized by upstream.Connect.
	httpSpec := backend.Def{Key: backend.Key{Profile: "p1", Server: "web"}, ProjectDir: "/tmp",
		Spec: spec.Server{URL: "http://127.0.0.1:1/mcp"}}
	// Fresh manager using the real upstream.Connect.
	m := backend.NewManager(backend.Deps{Gate: e.gate, Resolver: e.resolver}, time.Minute)
	defer m.Close()
	_, err := m.Acquire(ctx, httpSpec, backend.Listener{})
	if err == nil || !strings.HasPrefix(err.Error(), "server web: ") || strings.Count(err.Error(), "server web:") != 1 || strings.Contains(err.Error(), "connect web:") {
		t.Fatalf("connect err: %v", err)
	}
	// Resolve errors, private and shared, read alike.
	for _, shared := range []bool{false, true} {
		d := e.def("p1", "r", shared)
		d.Spec.Env = map[string]string{"K": "${keyring:missing}"}
		_, err := e.m.Acquire(ctx, d, backend.Listener{})
		if err == nil || !strings.HasPrefix(err.Error(), "server r: resolve: ") || strings.Count(err.Error(), "server r:") != 1 {
			t.Fatalf("shared=%v resolve err: %v", shared, err)
		}
	}
}

func TestCancelledConnectIsNotAFailure(t *testing.T) {
	e := newEnv(t, time.Minute)
	d := e.def("p1", "s", false)
	e.hang.Store(true)
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() { _, err := e.m.Acquire(ctx, d, backend.Listener{}); errc <- err }()
	waitFor(t, func() bool { return e.connects.Load() == 1 })
	cancel()
	if err := <-errc; err == nil {
		t.Fatal("expected error")
	}
	e.hang.Store(false)
	if _, err := e.m.Acquire(context.Background(), d, backend.Listener{}); err != nil {
		t.Fatal(err)
	}
	if got := e.Delays(); len(got) != 0 {
		t.Fatalf("backoff after cancelled connect: %v", got)
	}
}

func TestStopProfileOnlyTouchesItsSharedBackends(t *testing.T) {
	e := newEnv(t, time.Minute)
	ctx := context.Background()
	a := e.def("p1", "a", true)
	b := e.def("p2", "b", true)
	b.Spec.Env = map[string]string{"K": "${keyring:tok}", "X": "2"} // different shared identity
	if _, err := e.m.Acquire(ctx, a, backend.Listener{}); err != nil {
		t.Fatal(err)
	}
	bb, err := e.m.Acquire(ctx, b, backend.Listener{})
	if err != nil {
		t.Fatal(err)
	}
	e.m.Release(b.Key) // running, zero holders
	e.m.StopProfile("p1")
	if _, err := bb.Session().ListTools(ctx, nil); err != nil {
		t.Fatalf("unrelated shared backend was stopped: %v", err)
	}
	found := false
	for _, s := range e.m.Stats() {
		if s.Key == b.Key && s.Running {
			found = true
		}
		if s.Key.Profile == "p1" {
			t.Fatalf("p1 left: %+v", s)
		}
	}
	if !found {
		t.Fatal("shared backend of p2 not running")
	}
}

func TestSharedRestartsWhenExecutableChanges(t *testing.T) {
	e := newEnv(t, time.Minute)
	data, err := os.ReadFile(e.exe)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	v1, v2, link := filepath.Join(dir, "v1"), filepath.Join(dir, "v2"), filepath.Join(dir, "srv")
	if err := os.WriteFile(v1, data, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(v2, append(append([]byte{}, data...), 0), 0o755); err != nil {
		t.Fatal(err)
	}
	d := e.def("p1", "s", true)
	d.Spec.Command = link
	for _, v := range []string{v1, v2} {
		_ = os.Remove(link)
		if err := os.Symlink(v, link); err != nil {
			t.Fatal(err)
		}
		if _, err := e.m.Acquire(context.Background(), d, backend.Listener{}); err != nil {
			t.Fatal(err)
		}
	}
	if e.connects.Load() != 2 {
		t.Fatalf("connects=%d, shared backend kept running a changed executable", e.connects.Load())
	}
}

func TestStopServer(t *testing.T) {
	e := newEnv(t, time.Minute)
	ctx := context.Background()
	for _, s := range []string{"a", "b"} {
		if _, err := e.m.Acquire(ctx, e.def("p1", s, false), backend.Listener{}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.m.Acquire(ctx, e.def("p1", "shr", true), backend.Listener{}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.m.Acquire(ctx, e.def("p2", "shr", true), backend.Listener{}); err != nil {
		t.Fatal(err)
	}
	e.m.StopServer(backend.Key{Profile: "p1", Server: "a"})
	for _, s := range e.m.Stats() {
		if s.Key == (backend.Key{Profile: "p1", Server: "a"}) {
			t.Fatalf("p1/a still present: %+v", e.m.Stats())
		}
	}
	if running(e.m) != 3 { // p1/b + 2 holders of shr
		t.Fatalf("after a: %+v", e.m.Stats())
	}
	e.m.StopServer(backend.Key{Profile: "p1", Server: "shr"})
	if running(e.m) != 2 { // p1/b + p2 holder of shr
		t.Fatalf("after p1/shr: %+v", e.m.Stats())
	}
}

// Close stops backends in parallel, so shutdown takes about as long as the
// slowest backend, not the sum of all of them.
func TestCloseStopsBackendsInParallel(t *testing.T) {
	const n, delay = 4, 400 * time.Millisecond
	e := newEnv(t, time.Minute)
	var sessions []*mcp.ClientSession
	for i := range n {
		d := e.def("p1", fmt.Sprintf("s%d", i), false)
		d.Spec.Env["KEYHOLE_TESTSERVER_EXIT_DELAY_MS"] = fmt.Sprint(delay.Milliseconds())
		b, err := e.m.Acquire(context.Background(), d, backend.Listener{})
		if err != nil {
			t.Fatal(err)
		}
		sessions = append(sessions, b.Session())
	}
	start := time.Now()
	e.m.Close()
	took := time.Since(start)
	if took < delay {
		t.Fatalf("Close returned after %v, before the backends exited", took)
	}
	if took > 2*delay {
		t.Fatalf("Close took %v for %d backends that each take %v to exit: not parallel", took, n, delay)
	}
	for _, s := range sessions {
		if _, err := s.ListTools(context.Background(), nil); err == nil {
			t.Fatal("session open after Close")
		}
	}
}

// Close gives up waiting after its stop timeout.
func TestCloseWaitIsBounded(t *testing.T) {
	defer backend.SetCloseTimeout(200 * time.Millisecond)()
	e := newEnv(t, time.Minute)
	d := e.def("p1", "slow", false)
	d.Spec.Env["KEYHOLE_TESTSERVER_EXIT_DELAY_MS"] = "2000"
	if _, err := e.m.Acquire(context.Background(), d, backend.Listener{}); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	e.m.Close()
	if took := time.Since(start); took > time.Second {
		t.Fatalf("Close waited %v past its 200ms timeout", took)
	}
}

// A revoke that lands while a connect is in flight retires the slot; Acquire
// must ask the gate again before connecting on a fresh slot.
func TestRevokeDuringConnectAsksAgain(t *testing.T) {
	e := newEnv(t, time.Minute)
	d := e.def("p1", "a", false)
	var once sync.Once
	f := func() {
		once.Do(func() {
			e.appr.SetAnswer(false)
			e.gate.Revoke("p1", "a")
			e.m.StopServer(d.Key)
		})
	}
	e.onConn.Store(&f)
	_, err := e.m.Acquire(context.Background(), d, backend.Listener{})
	if err == nil {
		t.Fatal("Acquire succeeded after the approval was revoked mid-connect")
	}
	if n := e.connects.Load(); n != 1 {
		t.Fatalf("connects=%d, want 1: a revoked server was connected again", n)
	}
	if n := len(e.appr.AskedList()); n != 2 {
		t.Fatalf("asked %d times, want 2", n)
	}
}

func TestResolveErrorShowsNamesNotValues(t *testing.T) {
	e := newEnv(t, time.Minute)
	d := e.def("p1", "probe", false)
	d.Spec.Env = map[string]string{"API_TOKEN": "${op://Private/keyhole-test/password}", "K": "${keyring:tok}"}
	_, err := e.m.Acquire(context.Background(), d, backend.Listener{})
	want := `server probe: resolve: env API_TOKEN: resolve ${op://Private/keyhole-test/password}: no provider for scheme "op"`
	if err == nil || err.Error() != want {
		t.Fatalf("error\n got %v\nwant %s", err, want)
	}
}

type logBuf struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *logBuf) Write(p []byte) (int, error) { l.mu.Lock(); defer l.mu.Unlock(); return l.b.Write(p) }
func (l *logBuf) String() string              { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

// startFailures returns the logged "backend start failed" records.
func startFailures(t *testing.T, logs *logBuf) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
		if line == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("log line %q: %v", line, err)
		}
		if rec["msg"] == "backend start failed" {
			out = append(out, rec)
		}
	}
	return out
}

func TestStartFailureLoggedOncePerWindow(t *testing.T) {
	e := newEnv(t, time.Minute)
	logs := &logBuf{}
	m := backend.NewManager(backend.Deps{Resolver: e.resolver, Gate: e.gate, Now: e.clk.Now,
		Log: slog.New(slog.NewJSONHandler(logs, nil))}, time.Minute)
	defer m.Close()
	d := e.def("p1", "probe", false)
	d.Spec.Env = map[string]string{"K": "${keyring:tok}", "API_TOKEN": "${keyring:missing}"}
	for range 3 {
		if _, err := m.Acquire(context.Background(), d, backend.Listener{}); err == nil {
			t.Fatal("want failure")
		}
	}
	recs := startFailures(t, logs)
	if len(recs) != 1 {
		t.Fatalf("got %d start-failure records within the window, want 1:\n%s", len(recs), logs)
	}
	r := recs[0]
	if r["level"] != "WARN" || r["server"] != "probe" || r["profile"] != "p1" ||
		!strings.Contains(fmt.Sprint(r["err"]), "env API_TOKEN: resolve ${keyring:missing}") {
		t.Fatalf("record %v", r)
	}
	if strings.Contains(logs.String(), "s3cret") {
		t.Fatalf("log leaks a secret value:\n%s", logs)
	}

	// Another server, or another error, is logged on its own.
	d2 := e.def("p1", "other", false)
	d2.Spec.Env = d.Spec.Env
	_, _ = m.Acquire(context.Background(), d2, backend.Listener{})
	if n := len(startFailures(t, logs)); n != 2 {
		t.Fatalf("other server: %d records, want 2", n)
	}

	e.clk.Advance(30 * time.Second)
	_, _ = m.Acquire(context.Background(), d, backend.Listener{})
	if n := len(startFailures(t, logs)); n != 3 {
		t.Fatalf("after the window: %d records, want 3", n)
	}
}

func TestStartFailureLoggedForDenialAndConnect(t *testing.T) {
	e := newEnv(t, time.Minute)
	logs := &logBuf{}
	m := backend.NewManager(backend.Deps{Resolver: e.resolver, Gate: e.gate, Now: e.clk.Now,
		Connect: func(context.Context, string, spec.Resolved, string, upstream.Handlers) (*mcp.ClientSession, error) {
			return nil, errors.New("boom")
		},
		After: func(time.Duration) <-chan time.Time { c := make(chan time.Time, 1); c <- time.Time{}; return c },
		Log:   slog.New(slog.NewJSONHandler(logs, nil))}, time.Minute)
	defer m.Close()
	_, _ = m.Acquire(context.Background(), e.def("p1", "conn", false), backend.Listener{})
	e.appr.SetAnswer(false)
	_, _ = m.Acquire(context.Background(), e.def("p1", "deny", false), backend.Listener{})
	recs := startFailures(t, logs)
	if len(recs) != 2 || recs[0]["server"] != "conn" || !strings.Contains(fmt.Sprint(recs[0]["err"]), "boom") ||
		recs[1]["server"] != "deny" {
		t.Fatalf("records %v", recs)
	}
	if strings.Contains(logs.String(), "s3cret") {
		t.Fatalf("log leaks a secret value:\n%s", logs)
	}
}
