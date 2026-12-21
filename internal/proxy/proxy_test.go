package proxy_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/keyhole-mcp/keyhole/internal/approval"
	"github.com/keyhole-mcp/keyhole/internal/backend"
	"github.com/keyhole-mcp/keyhole/internal/config"
	"github.com/keyhole-mcp/keyhole/internal/proxy"
	"github.com/keyhole-mcp/keyhole/internal/secrets"
	"github.com/keyhole-mcp/keyhole/internal/spec"
	"github.com/keyhole-mcp/keyhole/internal/testutil"
)

const legacy = "2025-11-25"

type harness struct {
	m    *backend.Manager
	appr *approval.Fake
	exe  string
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	h := &harness{appr: &approval.Fake{Answer: true}, exe: testutil.BuildTestServer(t)}
	prov := &secrets.Fake{SchemeName: "keyring", Values: map[string]string{"tok": "fake-value"}}
	h.m = backend.NewManager(backend.Deps{
		Resolver: secrets.NewResolver([]secrets.Provider{prov}, time.Minute, time.Now),
		Gate:     approval.NewGate(h.appr, config.ApprovalConfig{Headless: "deny", MaxDenials: 3}, time.Second),
	}, time.Minute)
	t.Cleanup(h.m.Close)
	return h
}

func (h *harness) def(env map[string]string) backend.Def {
	e := map[string]string{"GREETING": "hello-env", "TOKEN": "${keyring:tok}"}
	for k, v := range env {
		e[k] = v
	}
	return backend.Def{
		Key:        backend.Key{Profile: "p1", Server: "srv"},
		ProjectDir: "/tmp",
		Spec:       spec.Server{Command: h.exe, Env: e},
	}
}

func (h *harness) endpoint(t *testing.T, env map[string]string, ttl time.Duration) *proxy.Endpoint {
	t.Helper()
	ep := proxy.New(h.m, h.def(env), ttl)
	t.Cleanup(ep.Close)
	return ep
}

// connect attaches an in-memory client speaking version ("" = latest).
func connect(t *testing.T, ep *proxy.Endpoint, opts *mcp.ClientOptions, version string) *mcp.ClientSession {
	t.Helper()
	ct, st := mcp.NewInMemoryTransports()
	ss, err := ep.Server().Connect(context.Background(), st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	c := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0"}, opts)
	cs, err := c.Connect(context.Background(), ct, &mcp.ClientSessionOptions{ProtocolVersion: version})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func resultText(t *testing.T, res *mcp.CallToolResult) string {
	t.Helper()
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

func call(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("call %s: %v", name, err)
	}
	return res
}

func answer(s string) func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
	return func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
		return &mcp.ElicitResult{Action: "accept", Content: map[string]any{"answer": s}}, nil
	}
}

var elicitCaps = &mcp.ClientCapabilities{Elicitation: &mcp.ElicitationCapabilities{Form: &mcp.FormElicitationCapabilities{}}}

func TestToolsMirrored(t *testing.T) {
	h := newHarness(t)
	for _, v := range []string{legacy, ""} {
		t.Run("protocol "+v, func(t *testing.T) {
			cs := connect(t, h.endpoint(t, nil, time.Minute), nil, v)
			ctx := context.Background()
			res, err := cs.ListTools(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			tools := map[string]*mcp.Tool{}
			for _, tl := range res.Tools {
				tools[tl.Name] = tl
			}
			for _, n := range []string{"echo_env", "ask_user", "slow", "crash"} {
				if tools[n] == nil {
					t.Fatalf("tool %s missing from %v", n, res.Tools)
				}
			}
			if d := tools["echo_env"].Description; d != "return an environment variable" {
				t.Fatalf("description %q", d)
			}
			schema, _ := json.Marshal(tools["echo_env"].InputSchema)
			if !strings.Contains(string(schema), `"name"`) {
				t.Fatalf("schema %s", schema)
			}

			ps, err := cs.ListPrompts(ctx, nil)
			if err != nil || len(ps.Prompts) != 2 {
				t.Fatalf("prompts %+v %v", ps, err)
			}
			gp, err := cs.GetPrompt(ctx, &mcp.GetPromptParams{Name: "greet", Arguments: map[string]string{"name": "Ann"}})
			if err != nil {
				t.Fatal(err)
			}
			if tc, ok := gp.Messages[0].Content.(*mcp.TextContent); !ok || tc.Text != "Hello, Ann!" {
				t.Fatalf("prompt %+v", gp.Messages[0].Content)
			}

			rs, err := cs.ListResources(ctx, nil)
			if err != nil || len(rs.Resources) != 1 || rs.Resources[0].URI != "test://hello" {
				t.Fatalf("resources %+v %v", rs, err)
			}
			rr, err := cs.ReadResource(ctx, &mcp.ReadResourceParams{URI: "test://hello"})
			if err != nil || rr.Contents[0].Text != "hello" {
				t.Fatalf("read %+v %v", rr, err)
			}
		})
	}
}

func TestMirrorErrorSurfaced(t *testing.T) {
	h := newHarness(t)
	h.appr.Answer = false
	cs := connect(t, h.endpoint(t, nil, time.Minute), nil, legacy)
	if _, err := cs.ListTools(context.Background(), nil); err == nil || !strings.Contains(err.Error(), "approval denied") {
		t.Fatalf("err %v", err)
	}
}

func TestCallForwarded(t *testing.T) {
	h := newHarness(t)
	cs := connect(t, h.endpoint(t, nil, time.Minute), nil, "")
	if got := resultText(t, call(t, cs, "echo_env", map[string]any{"name": "GREETING"})); got != "hello-env" {
		t.Fatalf("got %q", got)
	}
}

func TestCallErrorSanitizedOnce(t *testing.T) {
	h := newHarness(t)
	cs := connect(t, h.endpoint(t, nil, time.Minute), nil, legacy)
	_, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "crash"})
	if err == nil || !strings.Contains(err.Error(), "server srv: ") || strings.Count(err.Error(), "server srv") != 1 {
		t.Fatalf("err %v", err)
	}
}

func TestToolListChangedResync(t *testing.T) {
	h := newHarness(t)
	changed := make(chan struct{}, 10)
	cs := connect(t, h.endpoint(t, nil, time.Minute), &mcp.ClientOptions{
		ToolListChangedHandler: func(context.Context, *mcp.ToolListChangedRequest) { changed <- struct{}{} },
	}, legacy)
	if _, err := cs.ListTools(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	call(t, cs, "add_tool", nil)
	// tools/call does not refresh an already synced mirror, so late_tool
	// becomes callable only through the upstream list_changed resync.
	deadline := time.Now().Add(5 * time.Second)
	for {
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "late_tool"})
		if err == nil && resultText(t, res) == "late" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("late_tool not mirrored: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	select {
	case <-changed:
	case <-time.After(5 * time.Second):
		t.Fatal("no tools/list_changed downstream")
	}
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, tl := range res.Tools {
		found = found || tl.Name == "late_tool"
	}
	if !found {
		t.Fatalf("late_tool missing: %v", res.Tools)
	}
}

// A pre-2026 client whose elicitation round fails does not leave the call
// parked (and so blocking attribution) until the TTL.
func TestFailedSessionElicitationReleasesCall(t *testing.T) {
	h := newHarness(t)
	ep := h.endpoint(t, nil, time.Minute)
	fail := atomic.Bool{}
	fail.Store(true)
	cs := connect(t, ep, &mcp.ClientOptions{ElicitationHandler: func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
		if fail.Load() {
			return nil, errors.New("user went away")
		}
		return &mcp.ElicitResult{Action: "accept", Content: map[string]any{"answer": "ok"}}, nil
	}}, legacy)
	if _, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "ask_user", Arguments: map[string]any{"question": "q?"}}); err == nil {
		t.Fatal("expected the failed elicitation to fail the call")
	}
	if ep.Parked() != 0 {
		t.Fatalf("parked %d", ep.Parked())
	}
	fail.Store(false)
	deadline := time.Now().Add(2 * time.Second)
	for {
		got := resultText(t, call(t, cs, "ask_user", map[string]any{"question": "q?"}))
		if got == "ok" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("got %q", got)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Upstream elicitation (both upstream mechanisms) reaches a downstream client
// of either protocol generation that has an ElicitationHandler.
func TestElicitationSessionClient(t *testing.T) {
	h := newHarness(t)
	for _, up := range []struct {
		name string
		env  map[string]string
		tool string
	}{
		{"upstream input requests", nil, "ask_user"},
		{"upstream push", map[string]string{"KEYHOLE_TESTSERVER_MAX_PROTOCOL": legacy}, "ask_user_push"},
	} {
		for _, down := range []string{legacy, ""} {
			t.Run(up.name+"/downstream "+down, func(t *testing.T) {
				ep := h.endpoint(t, up.env, time.Minute)
				cs := connect(t, ep, &mcp.ClientOptions{ElicitationHandler: answer("42")}, down)
				if got := resultText(t, call(t, cs, up.tool, map[string]any{"question": "q?"})); got != "42" {
					t.Fatalf("got %q", got)
				}
				if ep.Parked() != 0 {
					t.Fatalf("parked %d", ep.Parked())
				}
				h.m.StopProfile("p1")
			})
		}
	}
}

func TestPromptElicitation(t *testing.T) {
	h := newHarness(t)
	for _, down := range []string{legacy, ""} {
		t.Run("downstream "+down, func(t *testing.T) {
			cs := connect(t, h.endpoint(t, nil, time.Minute), &mcp.ClientOptions{ElicitationHandler: answer("yes")}, down)
			gp, err := cs.GetPrompt(context.Background(), &mcp.GetPromptParams{Name: "confirm"})
			if err != nil {
				t.Fatal(err)
			}
			if tc, ok := gp.Messages[0].Content.(*mcp.TextContent); !ok || tc.Text != "confirmed: yes" {
				t.Fatalf("prompt %+v", gp.Messages[0].Content)
			}
		})
	}
}

// A 2026 client driving the retry loop itself: two input rounds in one call,
// replayed and mismatched request states are rejected.
func TestElicitationManualRetry(t *testing.T) {
	h := newHarness(t)
	ep := h.endpoint(t, nil, time.Minute)
	cs := connect(t, ep, &mcp.ClientOptions{
		Capabilities:   elicitCaps,
		MultiRoundTrip: &mcp.MultiRoundTripOptions{Disabled: true},
	}, "")
	ctx := context.Background()

	r1 := call(t, cs, "ask_twice", nil)
	if !r1.NeedsInput() || r1.RequestState == "" || len(r1.InputRequests) != 1 {
		t.Fatalf("round 1: %+v", r1)
	}
	if p, ok := r1.InputRequests["e1"].(*mcp.ElicitParams); !ok || p.Message != "first?" {
		t.Fatalf("round 1 request %+v", r1.InputRequests)
	}

	// Same state, different tool: unknown, and the parked call survives.
	bad, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "echo_env", RequestState: r1.RequestState,
		InputResponses: mcp.InputResponseMap{"e1": &mcp.ElicitResult{Action: "accept"}}})
	if err != nil || !bad.IsError || !strings.Contains(resultText(t, bad), "keyhole: elicitation expired or unknown") {
		t.Fatalf("mismatched retry: %+v %v", bad, err)
	}

	retry := func(state, ans string) *mcp.CallToolResult {
		t.Helper()
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "ask_twice", RequestState: state,
			InputResponses: mcp.InputResponseMap{"e1": &mcp.ElicitResult{Action: "accept", Content: map[string]any{"answer": ans}}}})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	r2 := retry(r1.RequestState, "a")
	if !r2.NeedsInput() || r2.RequestState == "" || r2.RequestState == r1.RequestState {
		t.Fatalf("round 2: %+v", r2)
	}
	if p, ok := r2.InputRequests["e1"].(*mcp.ElicitParams); !ok || p.Message != "second?" {
		t.Fatalf("round 2 request %+v", r2.InputRequests)
	}
	if replay := retry(r1.RequestState, "x"); !replay.IsError || !strings.Contains(resultText(t, replay), "expired or unknown") {
		t.Fatalf("replay: %+v", replay)
	}
	r3 := retry(r2.RequestState, "b")
	if r3.NeedsInput() || resultText(t, r3) != "a,b" {
		t.Fatalf("final: %+v %q", r3, resultText(t, r3))
	}
	if ep.Parked() != 0 {
		t.Fatalf("parked %d", ep.Parked())
	}
}

func TestElicitationDeclinedWithoutCapability(t *testing.T) {
	// A client without the elicitation capability gets the upstream
	// elicitation declined instead of an input request it cannot answer.
	h := newHarness(t)
	ep := h.endpoint(t, nil, time.Minute)
	cs := connect(t, ep, &mcp.ClientOptions{MultiRoundTrip: &mcp.MultiRoundTripOptions{Disabled: true}}, "")
	res := call(t, cs, "ask_user", map[string]any{"question": "q?"})
	if res.NeedsInput() || resultText(t, res) != "declined" {
		t.Fatalf("got %+v %q", res, resultText(t, res))
	}
}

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

func TestElicitationExpired(t *testing.T) {
	h := newHarness(t)
	ep := h.endpoint(t, nil, time.Minute)
	clk := &clock{t: time.Unix(1_000_000, 0)}
	ep.SetNow(clk.Now)
	cs := connect(t, ep, &mcp.ClientOptions{
		Capabilities:   elicitCaps,
		MultiRoundTrip: &mcp.MultiRoundTripOptions{Disabled: true},
	}, "")
	r1 := call(t, cs, "ask_user", map[string]any{"question": "q?"})
	if !r1.NeedsInput() {
		t.Fatalf("round 1: %+v", r1)
	}
	clk.Advance(2 * time.Minute)
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "ask_user", RequestState: r1.RequestState,
		InputResponses: mcp.InputResponseMap{"e1": &mcp.ElicitResult{Action: "accept", Content: map[string]any{"answer": "late"}}}})
	if err != nil || !res.IsError || !strings.Contains(resultText(t, res), "expired") {
		t.Fatalf("got %+v %v", res, err)
	}
	if ep.Parked() != 0 {
		t.Fatalf("parked %d", ep.Parked())
	}
	// The expired call no longer counts as in flight: a new call's
	// elicitation is attributed to it, not declined.
	r2 := call(t, cs, "ask_user", map[string]any{"question": "again?"})
	if !r2.NeedsInput() {
		t.Fatalf("after expiry: %+v %q", r2, resultText(t, r2))
	}
}

func TestParkedCallReleasedOnClose(t *testing.T) {
	h := newHarness(t)
	ep := proxy.New(h.m, h.def(nil), time.Minute)
	cs := connect(t, ep, &mcp.ClientOptions{
		Capabilities:   elicitCaps,
		MultiRoundTrip: &mcp.MultiRoundTripOptions{Disabled: true},
	}, "")
	if r := call(t, cs, "ask_user", map[string]any{"question": "q?"}); !r.NeedsInput() {
		t.Fatalf("round 1: %+v", r)
	}
	ep.Close()
	if ep.Parked() != 0 {
		t.Fatalf("parked %d", ep.Parked())
	}
	for _, s := range h.m.Stats() {
		if s.Refs != 0 {
			t.Fatalf("backend still held: %+v", s)
		}
	}
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func TestElicitationAmbiguousDeclined(t *testing.T) {
	var logs syncBuffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	h := newHarness(t)
	ep := h.endpoint(t, nil, time.Minute)
	// Both calls are in flight before either reaches the backend.
	var wg sync.WaitGroup
	wg.Add(2)
	ep.SetAfterBegin(func() { wg.Done(); wg.Wait() })
	// Both stay in flight until both upstream calls have returned, so each
	// elicitation sees two calls in flight.
	var ended sync.WaitGroup
	ended.Add(2)
	ep.SetBeforeEnd(func() { ended.Done(); ended.Wait() })
	var asked atomic.Int32
	cs := connect(t, ep, &mcp.ClientOptions{ElicitationHandler: func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
		asked.Add(1)
		return &mcp.ElicitResult{Action: "accept", Content: map[string]any{"answer": "x"}}, nil
	}}, legacy)
	if _, err := cs.ListTools(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	got := make([]string, 2)
	var calls sync.WaitGroup
	for i := range 2 {
		calls.Go(func() { got[i] = resultText(t, call(t, cs, "ask_user", map[string]any{"question": "q?"})) })
	}
	calls.Wait()
	if got[0] != "declined" || got[1] != "declined" || asked.Load() != 0 {
		t.Fatalf("got %q asked %d", got, asked.Load())
	}
	if !strings.Contains(logs.String(), "cannot attribute") {
		t.Fatalf("no warning logged: %s", logs.String())
	}
}

func TestCancellationPropagates(t *testing.T) {
	h := newHarness(t)
	cs := connect(t, h.endpoint(t, nil, time.Minute), nil, legacy)
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() {
		_, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "slow", Arguments: map[string]any{"ms": 5000}})
		errc <- err
	}()
	time.Sleep(300 * time.Millisecond)
	cancel()
	if err := <-errc; err == nil {
		t.Fatal("call not cancelled")
	}
	deadline := time.Now().Add(time.Second)
	for {
		if resultText(t, call(t, cs, "cancelled", nil)) == "1" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("upstream handler did not observe cancellation within 1s")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestProgressRelayed(t *testing.T) {
	h := newHarness(t)
	for _, v := range []string{legacy, ""} {
		t.Run("protocol "+v, func(t *testing.T) {
			var mu sync.Mutex
			var toks []any
			cs := connect(t, h.endpoint(t, nil, time.Minute), &mcp.ClientOptions{
				ProgressNotificationHandler: func(_ context.Context, req *mcp.ProgressNotificationClientRequest) {
					mu.Lock()
					toks = append(toks, req.Params.ProgressToken)
					mu.Unlock()
				},
			}, v)
			p := &mcp.CallToolParams{Name: "slow", Arguments: map[string]any{"ms": 200}}
			p.SetProgressToken("down-1")
			if _, err := cs.CallTool(context.Background(), p); err != nil {
				t.Fatal(err)
			}
			deadline := time.Now().Add(2 * time.Second)
			for {
				mu.Lock()
				got := append([]any(nil), toks...)
				mu.Unlock()
				if len(got) > 0 {
					if got[0] != "down-1" {
						t.Fatalf("token %v", got[0])
					}
					return
				}
				if time.Now().After(deadline) {
					t.Fatal("no progress relayed")
				}
				time.Sleep(10 * time.Millisecond)
			}
		})
	}
}

func TestUpstreamAdvertisesNoRootsOrSampling(t *testing.T) {
	h := newHarness(t)
	cs := connect(t, h.endpoint(t, nil, time.Minute), nil, legacy)
	var caps map[string]bool
	if err := json.Unmarshal([]byte(resultText(t, call(t, cs, "client_caps", nil))), &caps); err != nil {
		t.Fatal(err)
	}
	if caps["roots"] || caps["sampling"] || !caps["elicitation"] {
		t.Fatalf("upstream client caps %v", caps)
	}
}

func TestClosedEndpointRejects(t *testing.T) {
	h := newHarness(t)
	ep := proxy.New(h.m, h.def(nil), time.Minute)
	cs := connect(t, ep, nil, legacy)
	ep.Close()
	if _, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "echo_env"}); err == nil {
		t.Fatal("call after Close succeeded")
	}
}
