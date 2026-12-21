package dataplane_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/keyhole-mcp/keyhole/internal/approval"
	"github.com/keyhole-mcp/keyhole/internal/backend"
	"github.com/keyhole-mcp/keyhole/internal/config"
	"github.com/keyhole-mcp/keyhole/internal/dataplane"
	"github.com/keyhole-mcp/keyhole/internal/proxy"
	"github.com/keyhole-mcp/keyhole/internal/secrets"
	"github.com/keyhole-mcp/keyhole/internal/spec"
	"github.com/keyhole-mcp/keyhole/internal/testutil"
)

const (
	token  = "s3cret-token"
	v2026  = "2026-07-28"
	legacy = "2025-11-25"
)

type fakeReg struct {
	mu      sync.Mutex
	eps     map[string]dataplane.Endpoint
	token   string
	touched []string
}

func (r *fakeReg) Lookup(profile, server string) (dataplane.Endpoint, string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	ep, ok := r.eps[profile+"/"+server]
	return ep, r.token, ok
}

func (r *fakeReg) Touch(profile string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.touched = append(r.touched, profile)
}

func (r *fakeReg) set(profile, server string, ep dataplane.Endpoint) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.eps[profile+"/"+server] = ep
}

func (r *fakeReg) remove(profile, server string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.eps, profile+"/"+server)
}

func (r *fakeReg) touches() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.touched)
}

type env struct {
	reg *fakeReg
	m   *backend.Manager
	exe string
	srv *httptest.Server
	h   *dataplane.Handler
	url string // endpoint URL for p1/srv
}

func newEnv(t *testing.T, opts ...dataplane.Option) *env {
	t.Helper()
	e := &env{exe: testutil.BuildTestServer(t), reg: &fakeReg{eps: map[string]dataplane.Endpoint{}, token: token}}
	prov := &secrets.Fake{SchemeName: "keyring", Values: map[string]string{"tok": "fake-value"}}
	e.m = backend.NewManager(backend.Deps{
		Resolver: secrets.NewResolver([]secrets.Provider{prov}, time.Minute, time.Now),
		Gate:     approval.NewGate(&approval.Fake{Answer: true}, config.ApprovalConfig{Headless: "deny", MaxDenials: 3}, time.Second),
	}, time.Minute)
	t.Cleanup(e.m.Close)
	e.reg.set("p1", "srv", e.endpoint(t))

	// The handler is built after the listener so that it knows the real addr.
	e.srv = httptest.NewUnstartedServer(nil)
	e.h = dataplane.NewHandler(e.reg, e.srv.Listener.Addr().String(), opts...)
	e.srv.Config.Handler = e.h
	e.srv.Start()
	t.Cleanup(e.srv.Close)
	e.url = e.srv.URL + "/p/p1/srv/mcp"
	return e
}

func (e *env) endpoint(t *testing.T) *proxy.Endpoint {
	t.Helper()
	ep := proxy.New(e.m, backend.Def{
		Key:        backend.Key{Profile: "p1", Server: "srv"},
		ProjectDir: "/tmp",
		Spec:       spec.Server{Command: e.exe, Env: map[string]string{"GREETING": "hello-env", "TOKEN": "${keyring:tok}"}},
	}, time.Minute)
	t.Cleanup(ep.Close)
	return ep
}

type bearerRT struct{ base http.RoundTripper }

func (b bearerRT) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+token)
	return b.base.RoundTrip(r)
}

func (e *env) client(t *testing.T, opts *mcp.ClientOptions, version string) *mcp.ClientSession {
	t.Helper()
	return e.clientAt(t, e.url, opts, version)
}

func (e *env) clientAt(t *testing.T, url string, opts *mcp.ClientOptions, version string) *mcp.ClientSession {
	t.Helper()
	c := mcp.NewClient(&mcp.Implementation{Name: "dp-test", Version: "0"}, opts)
	cs, err := c.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint:   url,
		HTTPClient: &http.Client{Transport: bearerRT{http.DefaultTransport}},
	}, &mcp.ClientSessionOptions{ProtocolVersion: version})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func text(res *mcp.CallToolResult) string {
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

func httpGet(t *testing.T, url string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(t.Context(), "GET", url, http.NoBody)
	if err != nil {
		return nil, err
	}
	return http.DefaultClient.Do(req)
}

// reply is the status and header of a response whose body do already closed
// (without reading it: a GET may open an endless event stream).
type reply struct {
	StatusCode int
	Header     http.Header
}

func do(t *testing.T, method, url string, hdr map[string]string, body string) reply {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range hdr {
		if k == "Host" {
			req.Host = v
			continue
		}
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	return reply{StatusCode: resp.StatusCode, Header: resp.Header}
}

func authed(extra map[string]string) map[string]string {
	h := map[string]string{"Authorization": "Bearer " + token}
	for k, v := range extra {
		h[k] = v
	}
	return h
}

func TestUnknownPath404(t *testing.T) {
	e := newEnv(t)
	for _, p := range []string{"/", "/p/p1/srv", "/p/p1/srv/mcp/extra", "/p/p1/mcp", "/other"} {
		if got := do(t, "POST", e.srv.URL+p, authed(nil), "{}").StatusCode; got != 404 {
			t.Errorf("%s: %d", p, got)
		}
	}
}

func TestUnknownProfileOrServer404(t *testing.T) {
	e := newEnv(t)
	for _, p := range []string{"/p/nope/srv/mcp", "/p/p1/nope/mcp"} {
		if got := do(t, "POST", e.srv.URL+p, authed(nil), "{}").StatusCode; got != 404 {
			t.Errorf("%s: %d", p, got)
		}
	}
}

func TestBadToken401(t *testing.T) {
	e := newEnv(t)
	for name, h := range map[string]map[string]string{
		"missing":  nil,
		"wrong":    {"Authorization": "Bearer nope"},
		"prefix":   {"Authorization": "Bearer " + token + "x"},
		"basic":    {"Authorization": "Basic " + token},
		"noscheme": {"Authorization": token},
		"empty":    {"Authorization": "Bearer "},
	} {
		resp := do(t, "POST", e.url, h, "{}")
		if resp.StatusCode != 401 {
			t.Errorf("%s: %d", name, resp.StatusCode)
		}
		if got := resp.Header.Get("WWW-Authenticate"); got != "Bearer" {
			t.Errorf("%s: WWW-Authenticate %q", name, got)
		}
	}
	if n := e.reg.touches(); n != 0 {
		t.Fatalf("touched %d times without auth", n)
	}
}

func TestEmptyRegisteredTokenNeverMatches(t *testing.T) {
	e := newEnv(t)
	e.reg.token = ""
	for _, h := range []map[string]string{nil, {"Authorization": "Bearer "}, {"Authorization": "Bearer"}} {
		if got := do(t, "POST", e.url, h, "{}").StatusCode; got != 401 {
			t.Errorf("%v: %d", h, got)
		}
	}
}

func TestBearerSchemeCaseInsensitive(t *testing.T) {
	e := newEnv(t)
	resp := do(t, "POST", e.url, map[string]string{"Authorization": "bEaReR " + token}, "{}")
	if resp.StatusCode == 401 || resp.StatusCode == 403 || resp.StatusCode == 404 {
		t.Fatalf("status %d", resp.StatusCode)
	}
}

func TestForeignOrigin403(t *testing.T) {
	e := newEnv(t)
	_, port, _ := net.SplitHostPort(e.srv.Listener.Addr().String())
	for _, o := range []string{"http://evil.example", "null", "https://127.0.0.1:" + port, "http://127.0.0.1:1"} {
		if got := do(t, "POST", e.url, authed(map[string]string{"Origin": o}), "{}").StatusCode; got != 403 {
			t.Errorf("origin %q: %d", o, got)
		}
	}
	for _, o := range []string{"http://127.0.0.1:" + port, "http://localhost:" + port} {
		if got := do(t, "POST", e.url, authed(map[string]string{"Origin": o}), "{}").StatusCode; got == 403 {
			t.Errorf("origin %q rejected", o)
		}
	}
}

func TestBadHost403(t *testing.T) {
	e := newEnv(t)
	_, port, _ := net.SplitHostPort(e.srv.Listener.Addr().String())
	for _, h := range []string{"evil.example", "evil.example:" + port, "127.0.0.1:1", "localhost"} {
		if got := do(t, "POST", e.url, authed(map[string]string{"Host": h}), "{}").StatusCode; got != 403 {
			t.Errorf("host %q: %d", h, got)
		}
	}
	for _, h := range []string{"localhost:" + port, "LOCALHOST:" + port} {
		if got := do(t, "POST", e.url, authed(map[string]string{"Host": h}), "{}").StatusCode; got == 403 {
			t.Errorf("host %q rejected", h)
		}
	}
}

// Host/Origin are checked before routing and auth, so a rebinding attempt
// learns nothing about which profiles exist or whether the token was right.
func TestHostCheckedBeforeAuthAndRoute(t *testing.T) {
	e := newEnv(t)
	if got := do(t, "POST", e.srv.URL+"/p/nope/srv/mcp", map[string]string{"Host": "evil.example"}, "{}").StatusCode; got != 403 {
		t.Fatalf("got %d", got)
	}
	if got := do(t, "POST", e.url, map[string]string{"Origin": "http://evil.example"}, "{}").StatusCode; got != 403 {
		t.Fatalf("got %d", got)
	}
}

func TestTouchOnAuthedRequest(t *testing.T) {
	e := newEnv(t)
	do(t, "POST", e.url, authed(nil), "{}")
	if e.reg.touches() != 1 || e.reg.touched[0] != "p1" {
		t.Fatalf("touched %v", e.reg.touched)
	}
}

func TestSessionClientWorks(t *testing.T) {
	e := newEnv(t)
	cs := e.client(t, nil, legacy)
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "echo_env", Arguments: map[string]any{"name": "GREETING"}})
	if err != nil || text(res) != "hello-env" {
		t.Fatalf("%v %+v", err, res)
	}
}

func TestStatelessClientWorks(t *testing.T) {
	e := newEnv(t)
	cs := e.client(t, nil, v2026)
	if v := cs.InitializeResult().ProtocolVersion; v != v2026 {
		t.Fatalf("negotiated %q", v)
	}
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "echo_env", Arguments: map[string]any{"name": "GREETING"}})
	if err != nil || text(res) != "hello-env" {
		t.Fatalf("%v %+v", err, res)
	}
}

func answer(s string) func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
	return func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
		return &mcp.ElicitResult{Action: "accept", Content: map[string]any{"answer": s}}, nil
	}
}

func TestSessionClientElicitation(t *testing.T) {
	e := newEnv(t)
	cs := e.client(t, &mcp.ClientOptions{ElicitationHandler: answer("42")}, legacy)
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "ask_user", Arguments: map[string]any{"question": "q?"}})
	if err != nil || text(res) != "42" {
		t.Fatalf("%v %+v", err, res)
	}
}

// rpc posts one JSON-RPC request as a 2026-07-28 client and decodes the
// (JSON or SSE) response body.
func rpc(t *testing.T, url, method string, id int, params map[string]any) map[string]any {
	t.Helper()
	meta := map[string]any{
		mcp.MetaKeyProtocolVersion: v2026,
		mcp.MetaKeyClientInfo:      map[string]any{"name": "raw", "version": "0"},
		mcp.MetaKeyClientCapabilities: map[string]any{
			"elicitation": map[string]any{"form": map[string]any{}},
		},
	}
	params["_meta"] = meta
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	req, _ := http.NewRequestWithContext(t.Context(), "POST", url, bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("MCP-Protocol-Version", v2026)
	req.Header.Set("Mcp-Method", method)
	if n, ok := params["name"].(string); ok {
		req.Header.Set("Mcp-Name", n)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		t.Fatalf("%s: %d %s", method, resp.StatusCode, raw)
	}
	data := string(raw)
	if strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		for _, l := range strings.Split(data, "\n") {
			if rest, ok := strings.CutPrefix(l, "data:"); ok && strings.Contains(rest, `"result"`) {
				data = strings.TrimSpace(rest)
				break
			}
		}
	}
	var msg map[string]any
	if err := json.Unmarshal([]byte(data), &msg); err != nil {
		t.Fatalf("decode %q: %v", raw, err)
	}
	return msg
}

func TestStatelessElicitation(t *testing.T) {
	e := newEnv(t)
	first := rpc(t, e.url, "tools/call", 1, map[string]any{"name": "ask_user", "arguments": map[string]any{"question": "q?"}})
	r1, _ := first["result"].(map[string]any)
	if r1["resultType"] != "input_required" {
		t.Fatalf("round 1: %v", first)
	}
	state, _ := r1["requestState"].(string)
	reqs, _ := r1["inputRequests"].(map[string]any)
	if state == "" || len(reqs) != 1 {
		t.Fatalf("round 1: %v", first)
	}
	var key string
	for k := range reqs {
		key = k
	}
	second := rpc(t, e.url, "tools/call", 2, map[string]any{
		"name": "ask_user", "arguments": map[string]any{"question": "q?"},
		"requestState": state,
		"inputResponses": map[string]any{key: map[string]any{
			"action": "accept", "content": map[string]any{"answer": "42"},
		}},
	})
	r2, _ := second["result"].(map[string]any)
	if r2["resultType"] == "input_required" {
		t.Fatalf("round 2 still needs input: %v", second)
	}
	b, _ := json.Marshal(r2["content"])
	if !strings.Contains(string(b), "42") {
		t.Fatalf("round 2: %v", second)
	}
}

func TestHandlerRefreshedWhenEndpointReplaced(t *testing.T) {
	e := newEnv(t)
	cs := e.client(t, nil, v2026)
	call := func(cs *mcp.ClientSession) string {
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "echo_env", Arguments: map[string]any{"name": "GREETING"}})
		if err != nil {
			t.Fatal(err)
		}
		return text(res)
	}
	if call(cs) != "hello-env" {
		t.Fatal("first")
	}
	oldEP, _, _ := e.reg.Lookup("p1", "srv")
	old := oldEP.(*proxy.Endpoint)
	ep2 := proxy.New(e.m, backend.Def{
		Key:        backend.Key{Profile: "p1", Server: "srv"},
		ProjectDir: "/tmp",
		Spec:       spec.Server{Command: e.exe, Env: map[string]string{"GREETING": "second"}},
	}, time.Minute)
	t.Cleanup(ep2.Close)
	e.reg.set("p1", "srv", ep2)
	old.Close()
	if got := call(e.client(t, nil, v2026)); got != "second" {
		t.Fatalf("got %q", got)
	}
}

func TestPortInUseMessage(t *testing.T) {
	l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	addr := l.Addr().String()
	err = dataplane.Serve(context.Background(), addr, http.NotFoundHandler())
	if err == nil {
		t.Fatal("expected error")
	}
	want := "listen " + addr + ": address already in use (another keyhole running? change \"listen\" in config.toml)"
	if err.Error() != want {
		t.Fatalf("got %q want %q", err, want)
	}
	if !errors.Is(err, syscall.EADDRINUSE) {
		t.Fatalf("not EADDRINUSE: %v", err)
	}
}

func TestServeShutsDownOnCancel(t *testing.T) {
	l, _ := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	addr := l.Addr().String()
	_ = l.Close()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- dataplane.Serve(ctx, addr, http.NotFoundHandler()) }()
	deadline := time.Now().Add(3 * time.Second)
	for {
		resp, err := httpGet(t, "http://"+addr+"/")
		if err == nil {
			_ = resp.Body.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not return")
	}
}

func TestIdleSessionExpires(t *testing.T) {
	e := newEnv(t, dataplane.WithSessionTimeout(200*time.Millisecond))
	cs := e.client(t, nil, legacy)
	id := cs.ID()
	if id == "" {
		t.Fatal("no session id")
	}
	hdr := authed(map[string]string{"Mcp-Session-Id": id, "Accept": "application/json, text/event-stream", "MCP-Protocol-Version": legacy})
	deadline := time.Now().Add(3 * time.Second)
	for {
		if do(t, "GET", e.url, hdr, "").StatusCode == 404 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("idle session never expired")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestStatelessCancellationPropagates(t *testing.T) {
	e := newEnv(t)
	cs := e.client(t, nil, v2026)
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() {
		_, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "slow", Arguments: map[string]any{"ms": 5000}})
		errc <- err
	}()
	time.Sleep(500 * time.Millisecond)
	cancel()
	if err := <-errc; err == nil {
		t.Fatal("call not cancelled")
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "cancelled"})
		if err == nil && text(res) == "1" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("upstream did not observe cancellation")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestServeRejectsNonLoopback(t *testing.T) {
	for _, a := range []string{"0.0.0.0:7317", ":7317", "192.168.1.5:7317", "example.com:80", "[::]:7317", "nonsense"} {
		err := dataplane.Serve(context.Background(), a, http.NotFoundHandler())
		if err == nil || !strings.Contains(err.Error(), "listen") {
			t.Errorf("%s: %v", a, err)
		}
	}
}

func TestEvictOnLookupMiss(t *testing.T) {
	e := newEnv(t)
	do(t, "POST", e.url, authed(nil), "{}")
	if n := e.h.CacheLen(); n != 1 {
		t.Fatalf("cache %d", n)
	}
	e.reg.remove("p1", "srv")
	if got := do(t, "POST", e.url, authed(nil), "{}").StatusCode; got != 404 {
		t.Fatalf("got %d", got)
	}
	if n := e.h.CacheLen(); n != 0 {
		t.Fatalf("cache %d after removal", n)
	}
}

func TestGetDeleteNeedToken(t *testing.T) {
	e := newEnv(t)
	for _, m := range []string{"GET", "DELETE"} {
		if got := do(t, m, e.url, nil, "").StatusCode; got != 401 {
			t.Errorf("%s: %d", m, got)
		}
	}
}

func sessionHdr(id string) map[string]string {
	return authed(map[string]string{"Mcp-Session-Id": id, "Accept": "application/json, text/event-stream", "MCP-Protocol-Version": legacy})
}

func TestOldSessionGoneAfterEndpointReplaced(t *testing.T) {
	e := newEnv(t)
	cs := e.client(t, nil, legacy)
	e.reg.set("p1", "srv", e.endpoint(t))
	if got := do(t, "GET", e.url, sessionHdr(cs.ID()), "").StatusCode; got != 404 {
		t.Fatalf("got %d", got)
	}
}

// A session minted on one endpoint is not served by another, even with the
// other endpoint's valid token.
func TestSessionNotReplayableAcrossEndpoints(t *testing.T) {
	e := newEnv(t)
	e.reg.set("p2", "srv", e.endpoint(t))
	cs := e.client(t, nil, legacy)
	other := e.srv.URL + "/p/p2/srv/mcp"
	got := do(t, "GET", other, sessionHdr(cs.ID()), "").StatusCode
	if got < 400 {
		t.Fatalf("got %d", got)
	}
}

func TestListenRejectsNonLoopbackAndReportsInUse(t *testing.T) {
	if _, err := dataplane.Listen("0.0.0.0:0"); err == nil {
		t.Fatal("non-loopback accepted")
	}
	ln, err := dataplane.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	_, err = dataplane.Listen(ln.Addr().String())
	if !errors.Is(err, syscall.EADDRINUSE) || !strings.Contains(err.Error(), "another keyhole running?") {
		t.Fatalf("in use: %v", err)
	}
}

func TestServeListenerShutsDownOnCancel(t *testing.T) {
	ln, err := dataplane.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- dataplane.ServeListener(ctx, ln, http.NotFoundHandler()) }()
	resp, err := httpGet(t, "http://"+ln.Addr().String()+"/")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ServeListener did not return")
	}
}

// plainEndpoint is an endpoint that is not a proxy, like the built-in server.
type plainEndpoint struct{ s *mcp.Server }

func (p *plainEndpoint) Server() *mcp.Server { return p.s }

func TestNonProxyEndpointServed(t *testing.T) {
	e := newEnv(t)
	s := mcp.NewServer(&mcp.Implementation{Name: "plain", Version: "0"}, nil)
	mcp.AddTool(s, &mcp.Tool{Name: "ping"}, func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "pong"}}}, nil, nil
	})
	e.reg.set("p1", "plain", &plainEndpoint{s})
	url := e.srv.URL + "/p/p1/plain/mcp"
	for _, v := range []string{legacy, v2026} {
		cs := e.clientAt(t, url, nil, v)
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "ping"})
		if err != nil || text(res) != "pong" {
			t.Fatalf("%s: %v %+v", v, err, res)
		}
	}
}
