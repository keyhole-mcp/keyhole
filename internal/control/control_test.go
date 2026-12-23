package control_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/keyhole-mcp/keyhole/internal/approval"
	"github.com/keyhole-mcp/keyhole/internal/control"
	"github.com/keyhole-mcp/keyhole/internal/events"
	"github.com/keyhole-mcp/keyhole/internal/testutil"
)

// fakeSvc records calls and returns scripted results.
type fakeSvc struct {
	mu        sync.Mutex
	calls     []string
	err       error
	harnesses map[string][]string
}

func (f *fakeSvc) rec(s string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, s)
	return f.err
}

func (f *fakeSvc) Apply(_ context.Context, id string, req control.ApplyRequest) (control.ApplyResponse, error) {
	if err := f.rec("apply " + id + " " + req.ProjectDir); err != nil {
		return control.ApplyResponse{}, err
	}
	return control.ApplyResponse{Profile: id, Servers: map[string]control.ServerStatus{
		"a": {Status: control.StatusReady, URL: "http://x/p/" + id + "/a/mcp"},
	}, Harnesses: map[string][]string{"codex": {"old"}}}, nil
}
func (f *fakeSvc) Remove(id string) error { return f.rec("remove " + id) }
func (f *fakeSvc) List() []control.ProfileStatus {
	_ = f.rec("list")
	return []control.ProfileStatus{{ID: "p-1"}}
}
func (f *fakeSvc) Status() control.StatusResponse {
	_ = f.rec("status")
	return control.StatusResponse{Providers: []string{"keyring"}}
}
func (f *fakeSvc) FlushSecrets() { _ = f.rec("flush") }
func (f *fakeSvc) Approvals() control.ApprovalsResponse {
	_ = f.rec("approvals")
	return control.ApprovalsResponse{Approved: []approval.Entry{{Profile: "p", Server: "s"}}}
}
func (f *fakeSvc) Revoke(p, s string) error { return f.rec("revoke " + p + " " + s) }
func (f *fakeSvc) Approve(id string) error  { return f.rec("approve " + id) }
func (f *fakeSvc) Deny(id string) error     { return f.rec("deny " + id) }
func (f *fakeSvc) SetHarnesses(id string, managed map[string][]string) error {
	f.mu.Lock()
	f.harnesses = managed
	f.mu.Unlock()
	return f.rec("harnesses " + id)
}
func (f *fakeSvc) Prune() ([]string, error) { return []string{"gone-1"}, f.rec("prune") }
func (f *fakeSvc) AckEvents(upTo uint64)    { _ = f.rec("ack " + strconv.FormatUint(upTo, 10)) }

func sockPath(t *testing.T) string {
	t.Helper()
	// Short path: unix socket paths are limited to 104 bytes on darwin.
	d := testutil.ShortTempDir(t, "kh")
	return filepath.Join(d, "run", "control.sock")
}

func serve(t *testing.T, svc control.Service) (string, *control.Client) {
	t.Helper()
	p := sockPath(t)
	ctx, cancel := context.WithCancel(context.Background())
	ln, err := control.Listen(p)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- control.ServeListener(ctx, ln, control.NewHandler(svc)) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	return p, control.NewClient(p)
}

func TestPeerCredSameUIDAccepted(t *testing.T) {
	svc := &fakeSvc{}
	_, c := serve(t, svc)
	got, err := c.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "p-1" {
		t.Fatalf("list: %+v", got)
	}
}

func TestPeerCredOtherUIDRejected(t *testing.T) {
	var logs syncBuf
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(old)
	p := sockPath(t)
	ln, err := control.ListenForUID(p, os.Getuid()+1)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = control.ServeListener(ctx, ln, control.NewHandler(&fakeSvc{})) }()
	if _, err := control.NewClient(p).List(); err == nil {
		t.Fatal("connection from a foreign uid was served")
	}
	if !strings.Contains(logs.String(), "rejected connection from another user") {
		t.Fatalf("no rejection logged: %q", logs.String())
	}
}

type syncBuf struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

func TestSocketModeAndDir(t *testing.T) {
	p, _ := serve(t, &fakeSvc{})
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 || fi.Mode()&os.ModeSocket == 0 {
		t.Fatalf("socket mode %v", fi.Mode())
	}
	di, err := os.Stat(filepath.Dir(p))
	if err != nil {
		t.Fatal(err)
	}
	if di.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode %v", di.Mode())
	}
}

func TestSocketRemovedOnShutdown(t *testing.T) {
	p := sockPath(t)
	ln, err := control.Listen(p)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- control.ServeListener(ctx, ln, control.NewHandler(&fakeSvc{})) }()
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("socket left behind: %v", err)
	}
}

func TestStaleSocketReplaced(t *testing.T) {
	p := sockPath(t)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	stale, err := (&net.ListenConfig{}).Listen(t.Context(), "unix", p)
	if err != nil {
		t.Fatal(err)
	}
	stale.(*net.UnixListener).SetUnlinkOnClose(false)
	_ = stale.Close() // leaves a dead socket file
	ln, err := control.Listen(p)
	if err != nil {
		t.Fatalf("stale socket not replaced: %v", err)
	}
	_ = ln.Close()
}

func TestRegularFileNotRemoved(t *testing.T) {
	p := sockPath(t)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := control.Listen(p); err == nil || !strings.Contains(err.Error(), "not a socket") {
		t.Fatalf("got %v", err)
	}
	if b, _ := os.ReadFile(p); string(b) != "x" {
		t.Fatal("regular file was touched")
	}
}

func TestLiveSocketNotStolen(t *testing.T) {
	p, c := serve(t, &fakeSvc{})
	if _, err := control.Listen(p); err == nil || !strings.Contains(err.Error(), "already running") {
		t.Fatalf("got %v", err)
	}
	if _, err := c.List(); err != nil {
		t.Fatalf("first daemon broken: %v", err)
	}
}

func TestClientDaemonDown(t *testing.T) {
	p := sockPath(t)
	c := control.NewClient(p)
	check := func(err error) {
		t.Helper()
		if !errors.Is(err, control.ErrDaemonDown) {
			t.Fatalf("not ErrDaemonDown: %v", err)
		}
		want := "keyhole daemon is not running (socket " + p + "). Start it with: keyhole service install  (or: systemctl --user start keyhole / launchctl kickstart gui/$UID/io.github.keyhole-mcp.keyhole)"
		if err.Error() != want || !strings.Contains(err.Error(), "keyhole service install") {
			t.Fatalf("message %q", err)
		}
	}
	_, err := c.Status()
	check(err)
	// Refused: a dead socket file.
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	stale, err := (&net.ListenConfig{}).Listen(t.Context(), "unix", p)
	if err != nil {
		t.Fatal(err)
	}
	stale.(*net.UnixListener).SetUnlinkOnClose(false)
	_ = stale.Close()
	_, err = c.Apply(context.Background(), control.ApplyRequest{ProjectDir: t.TempDir()})
	check(err)
}

func TestRoutes(t *testing.T) {
	svc := &fakeSvc{}
	_, c := serve(t, svc)
	ctx := context.Background()
	dir := t.TempDir()
	resp, err := c.Apply(ctx, control.ApplyRequest{ProjectDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Servers["a"].Status != control.StatusReady || len(resp.Harnesses["codex"]) != 1 {
		t.Fatalf("apply resp %+v", resp)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(c.Remove("p-1"))
	st, err := c.Status()
	must(err)
	if len(st.Providers) != 1 {
		t.Fatalf("status %+v", st)
	}
	must(c.FlushSecrets())
	ap, err := c.Approvals()
	must(err)
	if len(ap.Approved) != 1 {
		t.Fatalf("approvals %+v", ap)
	}
	must(c.Revoke("p-1", "srv"))
	must(c.Approve("abcd"))
	must(c.Deny("abcd"))
	must(c.SetHarnesses("p-1", map[string][]string{"codex": {"a", "b"}}))
	removed, err := c.Prune()
	must(err)
	if len(removed) != 1 || removed[0] != "gone-1" {
		t.Fatalf("prune %v", removed)
	}
	svc.mu.Lock()
	defer svc.mu.Unlock()
	if len(svc.calls) < 10 || !strings.HasPrefix(svc.calls[0], "apply ") || svc.calls[0] == "apply  " {
		t.Fatalf("calls %q", svc.calls)
	}
	want := []string{"remove p-1", "status", "flush", "approvals", "revoke p-1 srv", "approve abcd", "deny abcd", "harnesses p-1", "prune"}
	for i, w := range want {
		if svc.calls[i+1] != w {
			t.Fatalf("call %d = %q, want %q (all %q)", i+1, svc.calls[i+1], w, svc.calls)
		}
	}
	if strings.Join(svc.harnesses["codex"], ",") != "a,b" {
		t.Fatalf("harnesses %v", svc.harnesses)
	}
}

func TestServiceErrorsMapToStatus(t *testing.T) {
	svc := &fakeSvc{err: control.Errorf(http.StatusForbidden, "approve needs %s mode", "cli")}
	_, c := serve(t, svc)
	err := c.Approve("x")
	var ce *control.Error
	if !errors.As(err, &ce) || ce.Code != http.StatusForbidden || ce.Msg != "approve needs cli mode" {
		t.Fatalf("got %#v", err)
	}
	svc.mu.Lock()
	svc.err = errors.New("internal detail")
	svc.mu.Unlock()
	err = c.Remove("x")
	if !errors.As(err, &ce) || ce.Code != http.StatusInternalServerError {
		t.Fatalf("got %#v", err)
	}
}

// rawDo sends a request over the socket without the typed client.
func rawDo(t *testing.T, p, method, path, body string) (int, string) {
	t.Helper()
	hc := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", p)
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

func TestUnknownRoute404JSON(t *testing.T) {
	p, _ := serve(t, &fakeSvc{})
	for _, r := range [][2]string{{"GET", "/"}, {"GET", "/v1/nope"}, {"POST", "/v1/profiles"}, {"GET", "/v1/profiles/x/y"}} {
		code, body := rawDo(t, p, r[0], r[1], "")
		if code != 404 || !strings.Contains(body, `"error"`) {
			t.Errorf("%s %s: %d %s", r[0], r[1], code, body)
		}
	}
}

func TestBadBodies(t *testing.T) {
	p, _ := serve(t, &fakeSvc{})
	big := `{"projectDir":"` + strings.Repeat("a", 2<<20) + `"}`
	if code, body := rawDo(t, p, "PUT", "/v1/profiles/p-1", big); code != http.StatusRequestEntityTooLarge || !strings.Contains(body, `"error"`) {
		t.Errorf("big body: %d %.200s", code, body)
	}
	if code, _ := rawDo(t, p, "PUT", "/v1/profiles/p-1", `{"bogus":1}`); code != 400 {
		t.Errorf("unknown field: %d", code)
	}
	if code, _ := rawDo(t, p, "PUT", "/v1/profiles/p-1/harnesses", `not json`); code != 400 {
		t.Errorf("bad json: %d", code)
	}
}

func TestPeerOtherUserReports(t *testing.T) {
	var (
		mu  sync.Mutex
		got []events.Source
	)
	report := func(k events.Kind, s events.Source) {
		if k != events.ControlOtherUser {
			t.Errorf("kind %s", k)
		}
		mu.Lock()
		got = append(got, s)
		mu.Unlock()
	}
	p := sockPath(t)
	ln, err := control.ListenForUIDReport(p, os.Getuid()+1, report)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = control.ServeListener(ctx, ln, control.NewHandler(&fakeSvc{})) }()
	if _, err := control.NewClient(p).List(); err == nil {
		t.Fatal("connection from a foreign uid was served")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) == 0 || got[0].Detail != strconv.Itoa(os.Getuid()) {
		t.Fatalf("reported %+v, want Detail = our uid", got)
	}
}

func TestEventsAckRoundTrip(t *testing.T) {
	svc := &fakeSvc{}
	p, c := serve(t, svc)
	if err := c.AckEvents(7); err != nil {
		t.Fatal(err)
	}
	svc.mu.Lock()
	calls := append([]string(nil), svc.calls...)
	svc.mu.Unlock()
	if len(calls) != 1 || calls[0] != "ack 7" {
		t.Fatalf("calls %v", calls)
	}
	if code, _ := rawDo(t, p, "POST", "/v1/events/ack", `not json`); code != 400 {
		t.Fatalf("malformed ack: %d", code)
	}
}
