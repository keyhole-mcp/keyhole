package upstream_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/keyhole-mcp/keyhole/internal/secrets"
	"github.com/keyhole-mcp/keyhole/internal/spec"
	"github.com/keyhole-mcp/keyhole/internal/testserver/server"
	"github.com/keyhole-mcp/keyhole/internal/testutil"
	"github.com/keyhole-mcp/keyhole/internal/upstream"
)

func callText(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) string {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("call %s: %v", name, err)
	}
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

func stdio(t *testing.T, h upstream.Handlers, env ...string) *mcp.ClientSession {
	t.Helper()
	exe := testutil.BuildTestServer(t)
	cs, err := upstream.Connect(context.Background(), "test", spec.Resolved{Command: exe, Env: env}, exe, h)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func TestStdioConnectEchoEnv(t *testing.T) {
	cs := stdio(t, upstream.Handlers{}, "FOO=bar")
	if got := callText(t, cs, "echo_env", map[string]any{"name": "FOO"}); got != "bar" {
		t.Fatalf("got %q", got)
	}
}

func TestStdioElicitHandlerCalled(t *testing.T) {
	for _, tc := range []struct{ name, maxProto, tool string }{
		{"2026 multi-round-trip", "", "ask_user"},
		{"2025 push", "2025-11-25", "ask_user_push"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var called bool
			var env []string
			if tc.maxProto != "" {
				env = append(env, "KEYHOLE_TESTSERVER_MAX_PROTOCOL="+tc.maxProto)
			}
			cs := stdio(t, upstream.Handlers{
				Elicit: func(_ context.Context, req *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
					called = true
					return &mcp.ElicitResult{Action: "accept", Content: map[string]any{"answer": "yes"}}, nil
				},
			}, env...)
			if got := callText(t, cs, tc.tool, map[string]any{"question": "ok?"}); !strings.Contains(got, "yes") {
				t.Fatalf("got %q", got)
			}
			if !called {
				t.Fatal("Elicit handler not called")
			}
		})
	}
}

func TestNegotiatesNewestProtocolVersion(t *testing.T) {
	cs := stdio(t, upstream.Handlers{})
	want := mcp.SupportedProtocolVersions()[0]
	if got := cs.InitializeResult().ProtocolVersion; got != want {
		t.Fatalf("protocol version %q, want %q", got, want)
	}
}

func TestStdioNilEnvDoesNotInheritDaemonEnv(t *testing.T) {
	t.Setenv("KEYHOLE_TEST_SENTINEL", "leaked")
	cs := stdio(t, upstream.Handlers{}) // no env at all
	if got := callText(t, cs, "echo_env", map[string]any{"name": "KEYHOLE_TEST_SENTINEL"}); got != "" {
		t.Fatalf("child inherited daemon env: %q", got)
	}
}

func TestStdioLookPathFallbackAndArgv0(t *testing.T) {
	exe := testutil.BuildTestServer(t)
	t.Setenv("PATH", filepath.Dir(exe))
	cs, err := upstream.Connect(context.Background(), "test",
		spec.Resolved{Command: filepath.Base(exe)}, "", upstream.Handlers{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cs.Close() }()
	if got := callText(t, cs, "argv0", nil); got != filepath.Base(exe) {
		t.Fatalf("argv0 = %q", got)
	}
}

func TestStdioArgv0StaysCommandWhenExeGiven(t *testing.T) {
	exe := testutil.BuildTestServer(t)
	cs, err := upstream.Connect(context.Background(), "test",
		spec.Resolved{Command: "my-command"}, exe, upstream.Handlers{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cs.Close() }()
	if got := callText(t, cs, "argv0", nil); got != "my-command" {
		t.Fatalf("argv0 = %q", got)
	}
}

func TestStdioCwd(t *testing.T) {
	exe := testutil.BuildTestServer(t)
	dir := t.TempDir()
	cs, err := upstream.Connect(context.Background(), "test",
		spec.Resolved{Command: exe, Cwd: dir}, exe, upstream.Handlers{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cs.Close() }()
	want, _ := filepath.EvalSymlinks(dir)
	got, _ := filepath.EvalSymlinks(callText(t, cs, "cwd", nil))
	if got != want {
		t.Fatalf("cwd = %q, want %q", got, want)
	}
}

type logSink struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logSink) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *logSink) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

func captureLogs(t *testing.T) *logSink {
	t.Helper()
	sink := &logSink{}
	// Info: backend stderr must be visible at the default daemon level.
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(sink, &slog.HandlerOptions{Level: slog.LevelInfo})))
	t.Cleanup(func() { slog.SetDefault(old) })
	return sink
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestStderrGoesToSlog(t *testing.T) {
	sink := captureLogs(t)
	stdio(t, upstream.Handlers{})
	waitFor(t, "stderr line", func() bool {
		out := sink.String()
		return strings.Contains(out, "testserver: started") && strings.Contains(out, "server=test")
	})
}

func TestStderrTrailingLineFlushedOnExit(t *testing.T) {
	sink := captureLogs(t)
	cs := stdio(t, upstream.Handlers{}, "KEYHOLE_TESTSERVER_MODE=partial-stderr")
	_ = cs.Close()
	waitFor(t, "trailing stderr line", func() bool { return strings.Contains(sink.String(), "no newline") })
}

func TestStdioCrashEndsSession(t *testing.T) {
	cs := stdio(t, upstream.Handlers{})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "crash"}); err == nil {
		t.Fatal("expected error from crashed call")
	}
	if ctx.Err() != nil {
		t.Fatal("crash was not reported promptly")
	}
	done := make(chan struct{})
	go func() { _ = cs.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("session did not end after crash")
	}
}

func TestConnectFailureReapsChild(t *testing.T) {
	defer upstream.SetTerminateDuration(200 * time.Millisecond)()
	exe := testutil.BuildTestServer(t)
	pidFile := filepath.Join(t.TempDir(), "pid")
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_, err := upstream.Connect(ctx, "bad", spec.Resolved{Command: exe, Env: []string{
		"KEYHOLE_TESTSERVER_MODE=garbage", "KEYHOLE_TESTSERVER_PIDFILE=" + pidFile,
	}}, exe, upstream.Handlers{})
	if err == nil {
		t.Fatal("expected connect error")
	}
	b, rerr := os.ReadFile(pidFile)
	if rerr != nil {
		t.Fatal(rerr)
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	waitFor(t, "child to be gone", func() bool { return syscall.Kill(pid, 0) != nil })
}

func TestHTTPConnectErrorDoesNotLeakURL(t *testing.T) {
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err = upstream.Connect(ctx, "web", spec.Resolved{
		URL: secrets.NewValue("http://" + addr + "/mcp?token=SECRET"),
	}, "", upstream.Handlers{})
	if err == nil {
		t.Fatal("expected error")
	}
	if strings.Contains(err.Error(), "SECRET") {
		t.Fatalf("error leaks URL: %v", err)
	}
	if !strings.Contains(err.Error(), "web") {
		t.Fatalf("error should name the server: %v", err)
	}
}

func TestStdioProgress(t *testing.T) {
	var mu sync.Mutex
	n := 0
	cs := stdio(t, upstream.Handlers{
		Progress: func(context.Context, *mcp.ProgressNotificationClientRequest) { mu.Lock(); n++; mu.Unlock() },
	})
	_, err := cs.CallTool(context.Background(), &mcp.CallToolParams{
		Meta: mcp.Meta{"progressToken": "p1"}, Name: "slow", Arguments: map[string]any{"ms": 100},
	})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if n == 0 {
		t.Fatal("no progress notifications")
	}
}

func TestHTTPHeadersInjected(t *testing.T) {
	var mu sync.Mutex
	var auths []string
	srv := server.New()
	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		auths = append(auths, r.Header.Get("Authorization"))
		mu.Unlock()
		h.ServeHTTP(w, r)
	}))
	defer ts.Close()
	r := spec.Resolved{
		URL:     secrets.NewValue(ts.URL),
		Headers: map[string]secrets.Value{"authorization": secrets.NewValue("Bearer s3cret")},
	}
	cs, err := upstream.Connect(context.Background(), "web", r, "", upstream.Handlers{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cs.Close() }()
	if _, err := cs.ListTools(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(auths) == 0 {
		t.Fatal("no requests")
	}
	for _, a := range auths {
		if a != "Bearer s3cret" {
			t.Fatalf("Authorization = %q", a)
		}
	}
}

func TestListChangedCallback(t *testing.T) {
	got := make(chan string, 4)
	cs := stdio(t, upstream.Handlers{ListChanged: func(kind string) { got <- kind }})
	callText(t, cs, "add_tool", nil)
	select {
	case k := <-got:
		if k != "tools" {
			t.Fatalf("kind %q", k)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no list_changed callback")
	}
}

func TestSanitizeErrorExported(t *testing.T) {
	r := spec.Resolved{URL: secrets.NewValue("https://u:pw@host.example/mcp?token=abc123")}
	cause := errors.New(`Post "https://u:pw@host.example/mcp?token=abc123": dial failed`)
	err := upstream.SanitizeError("srv", r, cause)
	if !strings.Contains(err.Error(), "srv") || strings.Contains(err.Error(), "abc123") || strings.Contains(err.Error(), "pw@") {
		t.Fatalf("not sanitized: %v", err)
	}
	if !errors.Is(err, cause) {
		t.Fatal("errors.Is lost")
	}
}

func TestSanitizeErrorDoesNotNestPrefixes(t *testing.T) {
	r := spec.Resolved{URL: secrets.NewValue("https://host.example/mcp?token=abc123")}
	first := upstream.SanitizeError("srv", r, errors.New("dial failed: abc123"))
	again := upstream.SanitizeError("srv", r, first)
	if strings.Count(again.Error(), "srv:") != 1 || !strings.HasPrefix(again.Error(), "server srv: ") {
		t.Fatalf("got %v", again)
	}
}

func TestHTTPCrossOriginRedirectRefused(t *testing.T) {
	var mu sync.Mutex
	var leaked, hits int
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits++
		if r.Header.Get("Authorization") != "" {
			leaked++
		}
		mu.Unlock()
		w.WriteHeader(http.StatusNotFound)
	}))
	defer other.Close()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/mcp", http.StatusTemporaryRedirect)
	}))
	defer ts.Close()
	r := spec.Resolved{
		URL:     secrets.NewValue(ts.URL + "/mcp?token=URLSECRET"),
		Headers: map[string]secrets.Value{"Authorization": secrets.NewValue("Bearer HDRSECRET")},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cs, err := upstream.Connect(ctx, "web", r, "", upstream.Handlers{})
	if err == nil {
		_ = cs.Close()
		t.Fatal("expected connect error on cross-origin redirect")
	}
	if strings.Contains(err.Error(), "URLSECRET") || strings.Contains(err.Error(), "HDRSECRET") {
		t.Fatalf("error leaks secret: %v", err)
	}
	if !strings.Contains(err.Error(), "redirect") {
		t.Fatalf("error should mention the refused redirect: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if leaked != 0 || hits != 0 {
		t.Fatalf("redirect target was contacted (%d hits, %d with Authorization)", hits, leaked)
	}
}

func TestSanitizeErrorRedactsURLVariants(t *testing.T) {
	raw := "https://user:p%40ss@host.example/hook/T0K3N%2Fx?token=abc%20123"
	r := spec.Resolved{URL: secrets.NewValue(raw)}
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	stripped := *u
	stripped.User = url.UserPassword("user", "***")
	forms := []string{
		raw,
		u.String(),
		u.Redacted(),
		stripped.String(),
		url.QueryEscape(raw),
		url.PathEscape(raw),
		strconv.Quote(raw),
		"p@ss", "abc 123", "/hook/T0K3N/x",
	}
	for _, f := range forms {
		err := upstream.SanitizeError("srv", r, errors.New(`Post "`+f+`": dial failed`))
		for _, s := range []string{"p@ss", "p%40ss", "p%2540ss", "abc", "T0K3N"} {
			if strings.Contains(err.Error(), s) {
				t.Errorf("form %q: %q leaks %q", f, err, s)
			}
		}
	}
}
