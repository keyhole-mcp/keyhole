package daemon_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/keyhole-mcp/keyhole/internal/approval"
	"github.com/keyhole-mcp/keyhole/internal/config"
	"github.com/keyhole-mcp/keyhole/internal/control"
	"github.com/keyhole-mcp/keyhole/internal/daemon"
	"github.com/keyhole-mcp/keyhole/internal/paths"
	"github.com/keyhole-mcp/keyhole/internal/profile"
	"github.com/keyhole-mcp/keyhole/internal/secrets"
	"github.com/keyhole-mcp/keyhole/internal/spec"
	"github.com/keyhole-mcp/keyhole/internal/testutil"
)

const secretValue = "S3CRET-VALUE"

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

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

type env struct {
	t       *testing.T
	exe     string
	dirs    paths.Dirs
	cfg     config.Config
	project string
	clk     *clock
	logs    *syncBuf
	appr    *approval.Fake
	client  *control.Client
	notes   *fakeNotifier // never the real desktop

	realApprover bool              // use the daemon's own approver instead of the Fake
	gui          approval.Approver // the dialog behind the daemon's own approver

	cancel context.CancelFunc
	done   chan error
}

func newEnv(t *testing.T) *env {
	t.Helper()
	cfg, err := config.Load(filepath.Join(t.TempDir(), "none.toml"))
	if err != nil {
		t.Fatal(err)
	}
	cfg.Listen = "127.0.0.1:0"
	rt := testutil.ShortTempDir(t, "khd") // short: unix socket path limit
	e := &env{
		t:       t,
		exe:     testutil.BuildTestServer(t),
		dirs:    paths.Dirs{Config: t.TempDir(), State: t.TempDir(), Runtime: filepath.Join(rt, "run")},
		cfg:     cfg,
		project: t.TempDir(),
		clk:     &clock{t: time.Now()},
		logs:    &syncBuf{},
		notes:   newFakeNotifier(),
	}
	e.client = control.NewClient(e.dirs.SocketPath())
	return e
}

// start runs the daemon with a fresh Fake approver answering yes.
func (e *env) start() {
	e.t.Helper()
	e.appr = &approval.Fake{Answer: true}
	prov := &secrets.Fake{SchemeName: "keyring", Values: map[string]string{"tok": secretValue}}
	ctx, cancel := context.WithCancel(context.Background())
	e.cancel, e.done = cancel, make(chan error, 1)
	go func() {
		var appr approval.Approver = e.appr
		if e.realApprover {
			appr = nil
		}
		e.done <- daemon.Run(ctx, e.cfg, e.dirs, daemon.Overrides{
			Approver:  appr,
			GUI:       e.gui,
			Providers: []secrets.Provider{prov},
			Now:       e.clk.Now,
			Logger:    slog.New(slog.NewJSONHandler(e.logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
			Notifier:  e.notes,
		})
	}()
	deadline := time.Now().Add(10 * time.Second)
	for {
		_, err := e.client.Status()
		if err == nil {
			break
		}
		select {
		case err := <-e.done:
			e.t.Fatalf("daemon exited: %v", err)
		default:
		}
		if !errors.Is(err, control.ErrDaemonDown) || time.Now().After(deadline) {
			e.t.Fatalf("daemon not ready: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	e.t.Cleanup(e.stop)
}

func (e *env) stop() {
	if e.cancel == nil {
		return
	}
	e.cancel()
	e.cancel = nil
	select {
	case err := <-e.done:
		if err != nil {
			e.t.Errorf("daemon: %v", err)
		}
	case <-time.After(15 * time.Second):
		e.t.Fatal("daemon did not stop")
	}
}

func (e *env) spec(env map[string]string) spec.File {
	return spec.File{MCPServers: map[string]spec.Server{"srv": {Command: e.exe, Env: env}}}
}

func (e *env) apply(f spec.File) control.ApplyResponse {
	e.t.Helper()
	resp, err := e.client.Apply(context.Background(), control.ApplyRequest{ProjectDir: e.project, Spec: f})
	if err != nil {
		e.t.Fatal(err)
	}
	return resp
}

type headerRT map[string]string

func (h headerRT) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	for k, v := range h {
		r.Header.Set(k, v)
	}
	return http.DefaultTransport.RoundTrip(r)
}

// callEnv calls echo_env through the endpoint and returns the text.
func callEnv(t *testing.T, st control.ServerStatus, name string) (string, error) {
	t.Helper()
	c := mcp.NewClient(&mcp.Implementation{Name: "daemon-test", Version: "0"}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cs, err := c.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: st.URL, HTTPClient: &http.Client{Transport: headerRT(st.Headers)},
	}, nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = cs.Close() }()
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "echo_env", Arguments: map[string]any{"name": name}})
	if err != nil {
		return "", err
	}
	if res.IsError {
		return "", errors.New("tool error")
	}
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String(), nil
}

func secretSpec(e *env) spec.File { return e.spec(map[string]string{"TOKEN": "${keyring:tok}"}) }

func TestApplyIdempotent(t *testing.T) {
	e := newEnv(t)
	e.start()
	r1 := e.apply(secretSpec(e))
	r2 := e.apply(secretSpec(e))
	s1, s2 := r1.Servers["srv"], r2.Servers["srv"]
	if s1.Status != control.StatusReady || s1.URL == "" || s1.Headers["Authorization"] == "" {
		t.Fatalf("first apply: %+v", r1)
	}
	if s1.URL != s2.URL || s1.Headers["Authorization"] != s2.Headers["Authorization"] {
		t.Fatalf("not idempotent: %+v vs %+v", s1, s2)
	}
	if !strings.HasPrefix(s1.Headers["Authorization"], "Bearer ") {
		t.Fatalf("header %q", s1.Headers["Authorization"])
	}
	id, _ := profile.ID(e.project)
	if r1.Profile != id || !strings.HasSuffix(s1.URL, "/p/"+id+"/srv/mcp") || !strings.HasPrefix(s1.URL, "http://127.0.0.1:") {
		t.Fatalf("profile %q url %q", r1.Profile, s1.URL)
	}
	if n := len(e.appr.AskedList()); n != 1 {
		t.Fatalf("asked %d times, want 1", n)
	}
	got, err := callEnv(t, s1, "TOKEN")
	if err != nil || got != secretValue {
		t.Fatalf("call: %q %v", got, err)
	}
	if n := len(e.appr.AskedList()); n != 1 {
		t.Fatalf("call re-asked: %d", n)
	}
}

func TestApplyChangedServerReasks(t *testing.T) {
	e := newEnv(t)
	e.start()
	e.apply(secretSpec(e))
	r := e.apply(e.spec(map[string]string{"TOKEN": "${keyring:tok}", "GREETING": "hi"}))
	if n := len(e.appr.AskedList()); n != 2 {
		t.Fatalf("asked %d times, want 2", n)
	}
	if got, err := callEnv(t, r.Servers["srv"], "GREETING"); err != nil || got != "hi" {
		t.Fatalf("changed spec not used: %q %v", got, err)
	}
}

func TestApplyDeniedStillGetsURL(t *testing.T) {
	e := newEnv(t)
	e.start()
	e.appr.SetAnswer(false)
	r := e.apply(secretSpec(e))
	st := r.Servers["srv"]
	if st.Status != control.StatusDenied || st.URL == "" || st.Headers["Authorization"] == "" {
		t.Fatalf("denied: %+v", st)
	}
	e.appr.SetErr(approval.ErrNoGUI)
	r = e.apply(e.spec(map[string]string{"TOKEN": "${keyring:tok}", "X": "1"}))
	if st := r.Servers["srv"]; st.Status != control.StatusError || !strings.Contains(st.Error, "no GUI") {
		t.Fatalf("no gui: %+v", st)
	}
}

func TestApplyNoRefsStdioAsksAndDenies(t *testing.T) {
	e := newEnv(t)
	e.start()
	e.appr.SetAnswer(false)
	st := e.apply(e.spec(nil)).Servers["srv"]
	if st.Status != control.StatusDenied {
		t.Fatalf("status: %+v", st)
	}
	if n := len(e.appr.AskedList()); n != 1 {
		t.Fatalf("asked %d", n)
	}
	if _, err := callEnv(t, st, "PATH"); err == nil {
		t.Fatal("denied server must not spawn")
	}
	before := len(e.appr.AskedList()) // the connection attempt asks again
	e.appr.SetAnswer(true)
	if st := e.apply(e.spec(map[string]string{"X": "1"})).Servers["srv"]; st.Status != control.StatusReady {
		t.Fatalf("approved: %+v", st)
	}
	if n := len(e.appr.AskedList()); n != before+1 {
		t.Fatalf("asked %d, want %d", n, before+1)
	}
}

func TestApplyNoRefsHTTPNotAsked(t *testing.T) {
	e := newEnv(t)
	e.start()
	e.appr.SetAnswer(false)
	f := spec.File{MCPServers: map[string]spec.Server{"web": {URL: "http://127.0.0.1:9/mcp"}}}
	if st := e.apply(f).Servers["web"]; st.Status != control.StatusReady {
		t.Fatalf("status: %+v", st)
	}
	if n := len(e.appr.AskedList()); n != 0 {
		t.Fatalf("asked %d", n)
	}
}

func rawDo(t *testing.T, sock, method, path, body string) (int, string) {
	t.Helper()
	hc := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", sock)
		},
	}}
	req, err := http.NewRequestWithContext(t.Context(), method, "http://keyhole"+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := hc.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestApplyIDMismatch400(t *testing.T) {
	e := newEnv(t)
	e.start()
	body := `{"projectDir":"` + e.project + `","spec":{"mcpServers":{}}}`
	code, out := rawDo(t, e.dirs.SocketPath(), "PUT", "/v1/profiles/wrong-12345678", body)
	if code != 400 || !strings.Contains(out, `"error"`) {
		t.Fatalf("%d %s", code, out)
	}
	id, _ := profile.ID(e.project)
	bad := `{"projectDir":"` + e.project + `","spec":{"mcpServers":{"bad name!":{"command":"x"}}}}`
	if code, out := rawDo(t, e.dirs.SocketPath(), "PUT", "/v1/profiles/"+id, bad); code != 400 || !strings.Contains(out, "server name") {
		t.Fatalf("invalid spec: %d %s", code, out)
	}
	if ps, _ := e.client.List(); len(ps) != 0 {
		t.Fatalf("profile stored after rejected apply: %+v", ps)
	}
}

func TestRemoveStopsBackends(t *testing.T) {
	e := newEnv(t)
	e.start()
	r := e.apply(secretSpec(e))
	if _, err := callEnv(t, r.Servers["srv"], "TOKEN"); err != nil {
		t.Fatal(err)
	}
	st, err := e.client.Status()
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Backends) != 1 || !st.Backends[0].Running {
		t.Fatalf("backends %+v", st.Backends)
	}
	if err := e.client.Remove(r.Profile); err != nil {
		t.Fatal(err)
	}
	st, _ = e.client.Status()
	if len(st.Backends) != 0 || len(st.Profiles) != 0 {
		t.Fatalf("after remove: %+v", st)
	}
	if _, err := callEnv(t, r.Servers["srv"], "TOKEN"); err == nil {
		t.Fatal("endpoint still served after remove")
	}
	var ce *control.Error
	if err := e.client.Remove(r.Profile); !errors.As(err, &ce) || ce.Code != 404 {
		t.Fatalf("second remove: %v", err)
	}
}

func TestApproveForbiddenUnlessCLIMode(t *testing.T) {
	e := newEnv(t)
	e.start()
	var ce *control.Error
	if err := e.client.Approve("abcd"); !errors.As(err, &ce) || ce.Code != 403 {
		t.Fatalf("deny mode: %v", err)
	}
	if err := e.client.Deny("abcd"); !errors.As(err, &ce) || ce.Code != 403 {
		t.Fatalf("deny mode deny: %v", err)
	}
	e.stop()

	e.cfg.Approval.Headless = "cli"
	e.start()
	if err := e.client.Approve("abcd"); !errors.As(err, &ce) || ce.Code != 404 {
		t.Fatalf("cli mode, unknown id: %v", err)
	}
}

func freePort(t *testing.T) string {
	t.Helper()
	l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	return l.Addr().String()
}

func TestRestartKeepsURLsAndReasks(t *testing.T) {
	e := newEnv(t)
	e.cfg.Listen = freePort(t)
	e.start()
	r1 := e.apply(secretSpec(e))
	if _, err := callEnv(t, r1.Servers["srv"], "TOKEN"); err != nil {
		t.Fatal(err)
	}
	e.stop()
	if _, err := os.Lstat(e.dirs.SocketPath()); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("socket not removed: %v", err)
	}

	e.start()
	// The persisted endpoint works without re-applying; approval is asked again.
	got, err := callEnv(t, r1.Servers["srv"], "TOKEN")
	if err != nil || got != secretValue {
		t.Fatalf("after restart: %q %v", got, err)
	}
	if n := len(e.appr.AskedList()); n != 1 {
		t.Fatalf("asked %d times after restart, want 1", n)
	}
	r2 := e.apply(secretSpec(e))
	s1, s2 := r1.Servers["srv"], r2.Servers["srv"]
	if s1.URL != s2.URL || s1.Headers["Authorization"] != s2.Headers["Authorization"] {
		t.Fatalf("changed across restart: %+v vs %+v", s1, s2)
	}
}

func TestStateHasNoSecrets(t *testing.T) {
	e := newEnv(t)
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(e.logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	e.start()
	r := e.apply(secretSpec(e))
	got, err := callEnv(t, r.Servers["srv"], "TOKEN")
	if err != nil || got != secretValue {
		t.Fatalf("call: %q %v", got, err)
	}
	if err := e.client.SetHarnesses(r.Profile, map[string][]string{"codex": {"srv"}}); err != nil {
		t.Fatal(err)
	}
	e.stop()
	n := 0
	for _, dir := range []string{e.dirs.State, e.dirs.Runtime, e.dirs.Config} {
		_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			n++
			if bytes.Contains(b, []byte(secretValue)) {
				t.Errorf("secret found in %s", p)
			}
			return nil
		})
	}
	if n == 0 {
		t.Fatal("no state files written")
	}
	if strings.Contains(e.logs.String(), secretValue) {
		t.Error("secret found in daemon logs")
	}
	tok := strings.TrimPrefix(r.Servers["srv"].Headers["Authorization"], "Bearer ")
	if strings.Contains(e.logs.String(), tok) {
		t.Error("endpoint token found in daemon logs")
	}
}

func TestSetHarnessesReturnedOnApply(t *testing.T) {
	e := newEnv(t)
	e.start()
	r := e.apply(e.spec(nil))
	if len(r.Harnesses) != 0 {
		t.Fatalf("harnesses %v", r.Harnesses)
	}
	if err := e.client.SetHarnesses(r.Profile, map[string][]string{"codex": {"srv", "old"}, "cursor": {"srv"}}); err != nil {
		t.Fatal(err)
	}
	r = e.apply(e.spec(nil))
	if strings.Join(r.Harnesses["codex"], ",") != "srv,old" || strings.Join(r.Harnesses["cursor"], ",") != "srv" {
		t.Fatalf("harnesses %v", r.Harnesses)
	}
	// Harnesses not named keep their names: overlapping applies of different
	// harnesses must not lose one.
	if err := e.client.SetHarnesses(r.Profile, map[string][]string{"cursor": {"new"}}); err != nil {
		t.Fatal(err)
	}
	r = e.apply(e.spec(nil))
	if strings.Join(r.Harnesses["codex"], ",") != "srv,old" || strings.Join(r.Harnesses["cursor"], ",") != "new" {
		t.Fatalf("harnesses %v", r.Harnesses)
	}
	var ce *control.Error
	if err := e.client.SetHarnesses("nope-00000000", nil); !errors.As(err, &ce) || ce.Code != 404 {
		t.Fatalf("unknown profile: %v", err)
	}
}

func TestPrune(t *testing.T) {
	e := newEnv(t)
	e.start()
	r := e.apply(e.spec(nil))
	if ids, err := e.client.Prune(); err != nil || len(ids) != 0 {
		t.Fatalf("fresh profile pruned: %v %v", ids, err)
	}
	e.clk.Advance(time.Duration(e.cfg.PruneAfter) + time.Hour)
	ids, err := e.client.Prune()
	if err != nil || len(ids) != 1 || ids[0] != r.Profile {
		t.Fatalf("prune: %v %v", ids, err)
	}
	if ps, _ := e.client.List(); len(ps) != 0 {
		t.Fatalf("still listed: %+v", ps)
	}
}

func TestStatusAndApprovals(t *testing.T) {
	e := newEnv(t)
	e.start()
	r := e.apply(secretSpec(e))
	st, err := e.client.Status()
	if err != nil {
		t.Fatal(err)
	}
	// the daemon stores the canonical dir (macOS: /var -> /private/var)
	dir, err := filepath.EvalSymlinks(e.project)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(st.Providers, ",") != "keyring" || len(st.Profiles) != 1 || st.Profiles[0].ID != r.Profile ||
		strings.Join(st.Profiles[0].Servers, ",") != "srv" || st.Profiles[0].ProjectDir != dir {
		t.Fatalf("status %+v", st)
	}
	ap, err := e.client.Approvals()
	if err != nil || len(ap.Approved) != 1 || ap.Approved[0].Server != "srv" {
		t.Fatalf("approvals %+v %v", ap, err)
	}
	if err := e.client.Revoke(r.Profile, "srv"); err != nil {
		t.Fatal(err)
	}
	if ap, _ := e.client.Approvals(); len(ap.Approved) != 0 {
		t.Fatalf("after revoke %+v", ap)
	}
	if err := e.client.FlushSecrets(); err != nil {
		t.Fatal(err)
	}
}

func TestReapplyAfterDenialStaysDenied(t *testing.T) {
	e := newEnv(t)
	e.start()
	e.appr.SetAnswer(false)
	for i := 1; i <= e.cfg.Approval.MaxDenials; i++ {
		if st := e.apply(secretSpec(e)).Servers["srv"]; st.Status != control.StatusDenied {
			t.Fatalf("apply %d: %+v", i, st)
		}
		if n := len(e.appr.AskedList()); n != i {
			t.Fatalf("apply %d asked %d times", i, n)
		}
	}
	// Auto-deny reached: still denied, no new dialog.
	if st := e.apply(secretSpec(e)).Servers["srv"]; st.Status != control.StatusDenied {
		t.Fatalf("auto-denied: %+v", st)
	}
	if n := len(e.appr.AskedList()); n != e.cfg.Approval.MaxDenials {
		t.Fatalf("asked after auto-deny: %d", n)
	}
}

func TestReapplyAfterRevokeAsks(t *testing.T) {
	e := newEnv(t)
	e.start()
	r := e.apply(secretSpec(e))
	if err := e.client.Revoke(r.Profile, "srv"); err != nil {
		t.Fatal(err)
	}
	e.appr.SetAnswer(false)
	if st := e.apply(secretSpec(e)).Servers["srv"]; st.Status != control.StatusDenied {
		t.Fatalf("after revoke: %+v", st)
	}
	if n := len(e.appr.AskedList()); n != 2 {
		t.Fatalf("asked %d, want 2", n)
	}
}

func TestReapplyAfterRestartAsks(t *testing.T) {
	e := newEnv(t)
	e.start()
	e.apply(secretSpec(e))
	e.stop()
	e.start()
	if st := e.apply(secretSpec(e)).Servers["srv"]; st.Status != control.StatusReady {
		t.Fatalf("after restart: %+v", st)
	}
	if n := len(e.appr.AskedList()); n != 1 {
		t.Fatalf("asked %d after restart, want 1", n)
	}
}

func TestRevokeUnknown404(t *testing.T) {
	e := newEnv(t)
	e.start()
	r := e.apply(e.spec(nil))
	var ce *control.Error
	for _, pair := range [][2]string{{"nope-00000000", "srv"}, {r.Profile, "nope"}} {
		if err := e.client.Revoke(pair[0], pair[1]); !errors.As(err, &ce) || ce.Code != 404 {
			t.Fatalf("revoke %v: %v", pair, err)
		}
	}
}

func TestSymlinkedProjectCanonical(t *testing.T) {
	e := newEnv(t)
	e.start()
	real, err := filepath.EvalSymlinks(e.project)
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(e.project, link); err != nil {
		t.Fatal(err)
	}
	e.project = link
	r := e.apply(secretSpec(e))
	ps, err := e.client.List()
	if err != nil || len(ps) != 1 || ps[0].ProjectDir != real {
		t.Fatalf("list %+v %v (want %s)", ps, err, real)
	}
	asked := e.appr.AskedList()
	if len(asked) != 1 || asked[0].ProjectDir != real {
		t.Fatalf("dialog project dir: %+v", asked)
	}
	if got, err := callEnv(t, r.Servers["srv"], "TOKEN"); err != nil || got != secretValue {
		t.Fatalf("call: %q %v", got, err)
	}
}

// A profile id is a short hash of the project dir; a colliding project must
// not take over another project's stored profile.
func TestApplyRefusesProfileOfAnotherProjectDir(t *testing.T) {
	e := newEnv(t)
	id, err := profile.ID(e.project)
	if err != nil {
		t.Fatal(err)
	}
	other, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	st, err := profile.Open(filepath.Join(e.dirs.State, "profiles.json"))
	if err != nil {
		t.Fatal(err)
	}
	stored := profile.Profile{ID: id, ProjectDir: other, Token: profile.NewToken(), Spec: e.spec(nil), Updated: time.Now()}
	if err := st.Put(stored); err != nil {
		t.Fatal(err)
	}
	e.start()
	_, err = e.client.Apply(context.Background(), control.ApplyRequest{ProjectDir: e.project, Spec: secretSpec(e)})
	var ce *control.Error
	if !errors.As(err, &ce) || ce.Code != http.StatusConflict || !strings.Contains(ce.Error(), other) {
		t.Fatalf("want 409 naming the other project, got %v", err)
	}
	ps, err := e.client.List()
	if err != nil || len(ps) != 1 || ps[0].ProjectDir != other {
		t.Fatalf("stored profile changed: %+v %v", ps, err)
	}
	if n := len(e.appr.AskedList()); n != 0 {
		t.Fatalf("approval asked %d times for a refused apply", n)
	}
}

func TestBackendStartFailureIsLogged(t *testing.T) {
	e := newEnv(t)
	e.start()
	r := e.apply(e.spec(map[string]string{"TOKEN": "${keyring:tok}", "API_TOKEN": "${keyring:missing}"}))
	if _, err := callEnv(t, r.Servers["srv"], "TOKEN"); err == nil {
		t.Fatal("want start failure")
	}
	logs := e.logs.String()
	if !strings.Contains(logs, `"msg":"backend start failed"`) || !strings.Contains(logs, `"server":"srv"`) ||
		!strings.Contains(logs, "env API_TOKEN: resolve ${keyring:missing}") {
		t.Fatalf("no start-failure record:\n%s", logs)
	}
	if strings.Contains(logs, secretValue) {
		t.Fatal("log leaks a secret value")
	}
}

func TestApplyFailsServerWithoutProvider(t *testing.T) {
	e := newEnv(t)
	e.start() // only the keyring provider is enabled
	f := spec.File{MCPServers: map[string]spec.Server{
		"probe": {Command: e.exe, Env: map[string]string{"K": "${keyring:tok}", "API_TOKEN": "${op://Private/keyhole-test/password}"}},
		"envs":  {Command: e.exe, EnvFrom: []string{"op-env:team"}},
		"ok":    {Command: e.exe, Env: map[string]string{"K": "${keyring:tok}"}},
	}}
	r := e.apply(f)
	for name, want := range map[string]string{
		"probe": `server probe uses ${op://Private/keyhole-test/password} but no provider for scheme "op" is enabled; enable [providers.onepassword] in the daemon config`,
		"envs":  `server envs uses ${op-env:team} but no provider for scheme "op-env" is enabled; enable [providers.onepassword] in the daemon config`,
	} {
		st := r.Servers[name]
		if st.Status != control.StatusError || st.Error != want || st.URL == "" {
			t.Errorf("%s: got %+v\nwant error %s", name, st, want)
		}
	}
	if st := r.Servers["ok"]; st.Status != control.StatusReady {
		t.Errorf("ok: %+v", st)
	}
	for _, req := range e.appr.AskedList() {
		if req.Server != "ok" {
			t.Errorf("asked approval for %s, which cannot start", req.Server)
		}
	}
}
