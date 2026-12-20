package daemon_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mahe-fi/keyhole/internal/control"
	"github.com/mahe-fi/keyhole/internal/profile"
	"github.com/mahe-fi/keyhole/internal/spec"
)

// connect opens a session to an endpoint with the given headers.
func connect(t *testing.T, url string, headers map[string]string) (*mcp.ClientSession, error) {
	t.Helper()
	c := mcp.NewClient(&mcp.Implementation{Name: "daemon-test", Version: "0"}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cs, err := c.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: url, HTTPClient: &http.Client{Transport: headerRT(headers)},
	}, nil)
	if err == nil {
		t.Cleanup(func() { _ = cs.Close() })
	}
	return cs, err
}

func toolNames(t *testing.T, cs *mcp.ClientSession) []string {
	t.Helper()
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tl := range res.Tools {
		names = append(names, tl.Name)
	}
	slices.Sort(names)
	return names
}

// httpStatus makes one POST to url with the headers and returns the status.
func httpStatus(t *testing.T, url string, headers map[string]string) int {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, url,
		strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode
}

func TestApplyEmptySpecServesBuiltin(t *testing.T) {
	e := newEnv(t)
	e.start()
	r := e.apply(spec.File{})
	if len(r.Servers) != 1 {
		t.Fatalf("servers = %+v, want only keyhole", r.Servers)
	}
	st := r.Servers["keyhole"]
	if st.Status != control.StatusReady || !strings.HasSuffix(st.URL, "/p/"+r.Profile+"/keyhole/mcp") ||
		!strings.HasPrefix(st.Headers["Authorization"], "Bearer ") {
		t.Fatalf("keyhole = %+v", st)
	}
	cs, err := connect(t, st.URL, st.Headers)
	if err != nil {
		t.Fatal(err)
	}
	if got := toolNames(t, cs); !slices.Equal(got, []string{"bootstrap", "validate"}) {
		t.Fatalf("tools = %v", got)
	}
	if ins := cs.InitializeResult().Instructions; !strings.Contains(ins, "bootstrap") {
		t.Fatalf("instructions over HTTP = %q", ins)
	}
	// Clients on 2025 protocol versions use the stateful initialize path.
	old, err := mcp.NewClient(&mcp.Implementation{Name: "daemon-test", Version: "0"}, nil).Connect(context.Background(),
		&mcp.StreamableClientTransport{Endpoint: st.URL, HTTPClient: &http.Client{Transport: headerRT(st.Headers)}},
		&mcp.ClientSessionOptions{ProtocolVersion: "2025-11-25"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = old.Close() })
	if ins := old.InitializeResult().Instructions; old.InitializeResult().ProtocolVersion != "2025-11-25" || !strings.Contains(ins, "bootstrap") {
		t.Fatalf("2025-11-25: version %q, instructions %q", old.InitializeResult().ProtocolVersion, ins)
	}
	if n := len(e.appr.AskedList()); n != 0 {
		t.Fatalf("approver asked %d times for the built-in server", n)
	}
}

func TestApplyIncludesBuiltin(t *testing.T) {
	e := newEnv(t)
	e.start()
	r := e.apply(secretSpec(e))
	if _, ok := r.Servers["srv"]; !ok {
		t.Fatalf("servers = %+v", r.Servers)
	}
	if st, ok := r.Servers["keyhole"]; !ok || st.Status != control.StatusReady {
		t.Fatalf("servers = %+v", r.Servers)
	}
}

func TestBuiltinValidateSeesStoredSpec(t *testing.T) {
	e := newEnv(t)
	e.start()
	r := e.apply(secretSpec(e))
	st := r.Servers["keyhole"]
	cs, err := connect(t, st.URL, st.Headers)
	if err != nil {
		t.Fatal(err)
	}
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "validate", Arguments: map[string]any{"spec": `{"mcpServers":{}}`}})
	if err != nil || res.IsError {
		t.Fatalf("%v %+v", err, res)
	}
	b, _ := json.Marshal(res.StructuredContent)
	var out struct{ Removed []string }
	if err := json.Unmarshal(b, &out); err != nil || !slices.Equal(out.Removed, []string{"srv"}) {
		t.Fatalf("validate = %s (%v)", b, err)
	}
}

func TestBuiltinWrongTokenAndOtherProfile(t *testing.T) {
	e := newEnv(t)
	e.start()
	a := e.apply(spec.File{}).Servers["keyhole"]
	other := t.TempDir()
	rb, err := e.client.Apply(context.Background(), control.ApplyRequest{ProjectDir: other, Harness: "claude", Spec: spec.File{}})
	if err != nil {
		t.Fatal(err)
	}
	b := rb.Servers["keyhole"]
	if code := httpStatus(t, a.URL, map[string]string{"Authorization": "Bearer wrong"}); code != http.StatusUnauthorized {
		t.Fatalf("wrong token: %d", code)
	}
	if code := httpStatus(t, b.URL, a.Headers); code != http.StatusUnauthorized {
		t.Fatalf("A's token on B's keyhole: %d", code)
	}
}

func TestBuiltinGoneAfterRemove(t *testing.T) {
	e := newEnv(t)
	e.start()
	r := e.apply(spec.File{})
	st := r.Servers["keyhole"]
	if err := e.client.Remove(r.Profile); err != nil {
		t.Fatal(err)
	}
	if code := httpStatus(t, st.URL, st.Headers); code != http.StatusNotFound {
		t.Fatalf("after remove: %d", code)
	}
}

func TestLegacyUserServerNamedKeyhole(t *testing.T) {
	e := newEnv(t)
	e.cfg.Listen = freePort(t)
	dir, err := filepath.EvalSymlinks(e.project)
	if err != nil {
		t.Fatal(err)
	}
	id, err := profile.ID(e.project)
	if err != nil {
		t.Fatal(err)
	}
	legacy := spec.File{MCPServers: map[string]spec.Server{
		"keyhole": {Command: e.exe},
		"srv":     {Command: e.exe, Env: map[string]string{"GREETING": "hi"}},
	}}
	const tok = "legacy-endpoint-token"
	p := profile.Profile{ID: id, ProjectDir: dir, Token: tok, Harness: "claude", Spec: legacy, Updated: time.Now()}
	data, err := json.Marshal([]profile.Profile{p})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(e.dirs.ProfilesFile()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.dirs.ProfilesFile(), data, 0o600); err != nil {
		t.Fatal(err)
	}
	e.start()

	hdr := map[string]string{"Authorization": "Bearer " + tok}
	base := "http://" + e.cfg.Listen + "/p/" + id + "/"
	cs, err := connect(t, base+"keyhole/mcp", hdr)
	if err != nil {
		t.Fatal(err)
	}
	if got := toolNames(t, cs); !slices.Equal(got, []string{"bootstrap", "validate"}) {
		t.Fatalf("keyhole tools = %v, want the built-in ones", got)
	}
	got, err := callEnv(t, control.ServerStatus{URL: base + "srv/mcp", Headers: hdr}, "GREETING")
	if err != nil || got != "hi" {
		t.Fatalf("srv: %q %v", got, err)
	}
	for _, a := range e.appr.AskedList() {
		if a.Server == "keyhole" {
			t.Fatal("approver asked for the user's keyhole server")
		}
	}
	logs := e.logs.String()
	if !strings.Contains(logs, "named keyhole") || !strings.Contains(logs, id) {
		t.Fatalf("no warning about the user server named keyhole:\n%s", logs)
	}

	_, err = e.client.Apply(context.Background(), control.ApplyRequest{ProjectDir: e.project, Harness: "claude", Spec: legacy})
	var ce *control.Error
	if !errors.As(err, &ce) || !strings.Contains(ce.Error(), "reserved") {
		t.Fatalf("re-apply: %v", err)
	}
}

func TestRestartKeepsBuiltin(t *testing.T) {
	e := newEnv(t)
	e.cfg.Listen = freePort(t)
	e.start()
	st := e.apply(spec.File{}).Servers["keyhole"]
	e.stop()
	e.start()
	cs, err := connect(t, st.URL, st.Headers)
	if err != nil {
		t.Fatal(err)
	}
	if got := toolNames(t, cs); !slices.Equal(got, []string{"bootstrap", "validate"}) {
		t.Fatalf("tools = %v", got)
	}
}

// TestBuiltinOutputHasNoTokenOrSecret calls every built-in tool through the
// real endpoint after the secret was resolved, and checks no output carries
// the endpoint token or the secret value.
func TestBuiltinOutputHasNoTokenOrSecret(t *testing.T) {
	e := newEnv(t)
	e.start()
	r := e.apply(secretSpec(e))
	if got, err := callEnv(t, r.Servers["srv"], "TOKEN"); err != nil || got != secretValue {
		t.Fatalf("srv: %q %v", got, err)
	}
	st := r.Servers["keyhole"]
	token := strings.TrimPrefix(st.Headers["Authorization"], "Bearer ")
	cs, err := connect(t, st.URL, st.Headers)
	if err != nil {
		t.Fatal(err)
	}
	draft, err := json.Marshal(secretSpec(e))
	if err != nil {
		t.Fatal(err)
	}
	calls := map[string]map[string]any{"bootstrap": {}, "validate": {"spec": string(draft)}}
	for tool, args := range calls {
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: args})
		if err != nil || res.IsError {
			t.Fatalf("%s: %v %+v", tool, err, res)
		}
		b, err := json.Marshal(res)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), token) || strings.Contains(string(b), secretValue) {
			t.Errorf("%s output contains the token or the secret value", tool)
		}
	}
}
