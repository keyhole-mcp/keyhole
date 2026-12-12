package upstream_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mahe-fi/keyhole/internal/secrets"
	"github.com/mahe-fi/keyhole/internal/spec"
	"github.com/mahe-fi/keyhole/internal/testserver/server"
	"github.com/mahe-fi/keyhole/internal/testutil"
	"github.com/mahe-fi/keyhole/internal/upstream"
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

func TestConnectDoesNotPinProtocolVersion(t *testing.T) {
	src, err := os.ReadFile("upstream.go")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(src), "ProtocolVersion") {
		t.Fatal("upstream.go must not pin a protocol version")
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
	defer cs.Close()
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
