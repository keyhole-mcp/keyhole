//go:build integration

// Package e2e runs the real keyhole binary (built with -tags integration so
// the [testing] fakes are available) against the real test MCP server.
package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/pelletier/go-toml/v2"

	"github.com/keyhole-mcp/keyhole/internal/testutil"
)

// fakeValue is the secret the fake provider hands out. It must never reach
// disk.
const fakeValue = "e2e-secret-4f9c1d7a"

var (
	buildOnce sync.Once
	binPath   string
	buildErr  error
)

func moduleRoot() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..")
}

func goBin() string {
	if p, err := exec.LookPath("go"); err == nil {
		return p
	}
	return "go"
}

func buildKeyhole(t *testing.T) string {
	t.Helper()
	buildOnce.Do(func() {
		dir, err := os.MkdirTemp("", "keyhole-e2e-bin-")
		if err != nil {
			buildErr = err
			return
		}
		binPath = filepath.Join(dir, "keyhole")
		cmd := exec.CommandContext(context.Background(), goBin(), "build", "-tags", "integration", "-o", binPath, "./cmd/keyhole")
		cmd.Dir = moduleRoot()
		if out, err := cmd.CombinedOutput(); err != nil {
			buildErr = fmt.Errorf("%w: %s", err, out)
		}
	})
	if buildErr != nil {
		t.Fatalf("build keyhole: %v", buildErr)
	}
	return binPath
}

// syncBuf is a goroutine-safe buffer for the daemon's stderr.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

type rig struct {
	t       *testing.T
	bin     string
	env     []string
	state   string
	config  string // the daemon config file; it holds the fake secret
	project string
	proc    *proc
	logs    *syncBuf
}

// layout is where the daemon under test finds its config, state and socket.
type layout struct {
	env    []string // HOME and, on Linux, XDG_* variables
	config string   // config.toml path
	state  string   // state dir
	sock   string   // control socket path
}

// newLayout mirrors internal/paths for root. Linux uses XDG_* directories.
// macOS ignores XDG and uses ~/Library/Application Support/keyhole for
// everything, so HOME is moved under root; root must then be short (under
// /tmp, not $TMPDIR) for the socket path to fit the 104-byte sun_path.
func newLayout(t *testing.T, root string) layout {
	t.Helper()
	home := filepath.Join(root, "h")
	var l layout
	switch runtime.GOOS {
	case "darwin":
		dir := filepath.Join(home, "Library", "Application Support", "keyhole")
		l = layout{
			env:    []string{"HOME=" + home},
			config: filepath.Join(dir, "config.toml"),
			state:  dir,
			sock:   filepath.Join(dir, "control.sock"),
		}
	default:
		cfgHome, stateHome, runtimeDir := filepath.Join(root, "c"), filepath.Join(root, "s"), filepath.Join(root, "r")
		l = layout{
			env: []string{
				"HOME=" + home,
				"XDG_CONFIG_HOME=" + cfgHome,
				"XDG_STATE_HOME=" + stateHome,
				"XDG_RUNTIME_DIR=" + runtimeDir,
			},
			config: filepath.Join(cfgHome, "keyhole", "config.toml"),
			state:  stateHome,
			sock:   filepath.Join(runtimeDir, "keyhole", "control.sock"),
		}
		if err := os.MkdirAll(runtimeDir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range []string{home, filepath.Dir(l.config), l.state} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if len(l.sock) >= 104 {
		t.Fatalf("control socket path too long for sun_path (%d bytes): %s", len(l.sock), l.sock)
	}
	return l
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	return l.Addr().(*net.TCPAddr).Port
}

// newRig starts a daemon in an isolated environment. Nothing of the real home
// directory, keyring or display is reachable from it.
func newRig(t *testing.T) *rig {
	t.Helper()
	bin := buildKeyhole(t)
	server := testutil.BuildTestServer(t)

	// Short root: the control socket path must fit sun_path.
	root := testutil.ShortTempDir(t, "kh")
	l := newLayout(t, root)
	config := fmt.Sprintf(`listen = "127.0.0.1:%d"

# Never the real desktop: on macOS osascript would post to it.
[notifications]
desktop = false

[testing]
fake_approver = "allow"

[testing.fake_provider]
scheme = "keyring"

[testing.fake_provider.values]
t = %q
`, freePort(t), fakeValue)
	if err := os.WriteFile(l.config, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}

	project := filepath.Join(root, "proj")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, project, "init", "-q")
	spec := fmt.Sprintf(`{"mcpServers":{"t":{"command":%q,"env":{"TOKEN":"${keyring:t}"}}}}`, server)
	if err := os.WriteFile(filepath.Join(project, "keyhole.json"), []byte(spec), 0o600); err != nil {
		t.Fatal(err)
	}

	// Minimal environment: no DISPLAY/WAYLAND_DISPLAY, no session bus.
	env := append([]string{"PATH=" + os.Getenv("PATH")}, l.env...)
	r := &rig{t: t, bin: bin, env: env, state: l.state, config: l.config, project: project, logs: &syncBuf{}}
	r.startDaemon(l.sock)
	return r
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	// Drop GIT_DIR, GIT_INDEX_FILE and the like that a git hook exports.
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GIT_") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// proc is a started process whose exit is observed by exactly one goroutine,
// so any number of readers can wait on exited without consuming a result.
type proc struct {
	cmd     *exec.Cmd
	exited  chan struct{}
	exitErr error // valid after exited is closed
}

func startProc(cmd *exec.Cmd) (*proc, error) {
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	p := &proc{cmd: cmd, exited: make(chan struct{})}
	go func() {
		p.exitErr = cmd.Wait()
		close(p.exited)
	}()
	return p, nil
}

// kill stops the process if it is still running and waits (bounded) for it.
func (p *proc) kill() {
	select {
	case <-p.exited:
		return
	default:
	}
	_ = p.cmd.Process.Kill()
	select {
	case <-p.exited:
	case <-time.After(5 * time.Second):
	}
}

// waitReady waits until the unix socket accepts connections. It returns an
// error promptly if the process exits first or the timeout passes.
func (p *proc) waitReady(sock string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		if c, err := (&net.Dialer{}).DialContext(context.Background(), "unix", sock); err == nil {
			_ = c.Close()
			return nil
		}
		select {
		case <-p.exited:
			return fmt.Errorf("process exited early: %w", p.exitErr)
		default:
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("control socket %s never appeared", sock)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (r *rig) startDaemon(sock string) {
	r.t.Helper()
	cmd := exec.Command(r.bin, "daemon") //nolint:noctx // lifetime is managed by proc and stop
	cmd.Env = r.env
	cmd.Stderr = r.logs
	p, err := startProc(cmd)
	if err != nil {
		r.t.Fatal(err)
	}
	r.proc = p
	r.t.Cleanup(p.kill)
	if err := p.waitReady(sock, 15*time.Second); err != nil {
		r.t.Fatalf("%v\n%s", err, r.logs)
	}
}

// keyhole runs a client command in the project and returns its output.
func (r *rig) keyhole(args ...string) string {
	r.t.Helper()
	cmd := exec.CommandContext(r.t.Context(), r.bin, args...)
	cmd.Env = r.env
	cmd.Dir = r.project
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatalf("keyhole %v: %v\n%s\ndaemon log:\n%s", args, err, out, r.logs)
	}
	return string(out)
}

func (r *rig) stop() {
	r.t.Helper()
	if err := r.proc.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		r.t.Fatal(err)
	}
	select {
	case <-r.proc.exited:
		if r.proc.exitErr != nil {
			r.t.Fatalf("daemon did not exit cleanly: %v\n%s", r.proc.exitErr, r.logs)
		}
	case <-time.After(15 * time.Second):
		r.t.Fatalf("daemon did not stop after SIGTERM\n%s", r.logs)
	}
}

type endpoint struct {
	url     string
	headers map[string]string
}

type headerRT map[string]string

func (h headerRT) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	for k, v := range h {
		req.Header.Set(k, v)
	}
	return http.DefaultTransport.RoundTrip(req)
}

func callEchoEnv(t *testing.T, ep endpoint) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	c := mcp.NewClient(&mcp.Implementation{Name: "e2e", Version: "0"}, nil)
	cs, err := c.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: ep.url, HTTPClient: &http.Client{Transport: headerRT(ep.headers)},
	}, nil)
	if err != nil {
		t.Fatalf("connect %s: %v", ep.url, err)
	}
	defer func() { _ = cs.Close() }()
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "echo_env", Arguments: map[string]any{"name": "TOKEN"}})
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

// grepTree fails if any file under dir, other than skip, contains needle.
func grepTree(t *testing.T, dir, needle string, skip ...string) {
	t.Helper()
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		// An unreadable file or directory fails the walk: skipping it would
		// leave it unchecked. One that vanished meanwhile (the daemon still
		// runs and saves through a temp file) has nothing left to check.
		if err != nil {
			if p != dir && errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if !d.Type().IsRegular() || slices.Contains(skip, p) {
			return nil
		}
		b, err := os.ReadFile(p)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if bytes.Contains(b, []byte(needle)) {
			t.Errorf("secret found in %s", p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func (r *rig) finish() {
	r.t.Helper()
	grepTree(r.t, r.state, fakeValue, r.config) // on macOS the config shares the state dir
	grepTree(r.t, r.project, fakeValue)
	if strings.Contains(r.logs.String(), fakeValue) {
		r.t.Error("secret found in daemon log")
	}
	if !strings.Contains(r.logs.String(), "TESTING BUILD") {
		r.t.Error("daemon did not log the testing-build warning")
	}
	r.keyhole("remove")
	r.stop()
}

func readGitignore(t *testing.T, project string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(project, ".gitignore"))
	if err != nil {
		t.Fatalf("gitignore: %v", err)
	}
	return string(b)
}

func TestE2EClaudeFlow(t *testing.T) {
	r := newRig(t)
	r.keyhole("apply")

	path := filepath.Join(r.project, ".mcp.json")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		MCPServers map[string]struct {
			Type    string            `json:"type"`
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	e, ok := f.MCPServers["t"]
	if !ok || e.URL == "" || e.Headers["Authorization"] == "" {
		t.Fatalf("bad .mcp.json: %s", b)
	}
	if !strings.Contains(readGitignore(t, r.project), ".mcp.json") {
		t.Error(".mcp.json is not gitignored")
	}

	if got := callEchoEnv(t, endpoint{e.URL, e.Headers}); got != fakeValue {
		t.Fatalf("echo_env returned %d bytes, want the fake value (%d bytes)", len(got), len(fakeValue))
	}
	grepTree(t, filepath.Dir(path), fakeValue)

	r.finish()

	b, err = os.ReadFile(path)
	if err == nil {
		f.MCPServers = nil
		if err := json.Unmarshal(b, &f); err != nil {
			t.Fatal(err)
		}
		if len(f.MCPServers) != 0 {
			t.Errorf("entries remain after remove: %s", b)
		}
	}
}

func TestE2ECursorFlow(t *testing.T) {
	r := newRig(t)
	r.keyhole("apply", "--harness", "cursor")

	path := filepath.Join(r.project, ".cursor", "mcp.json")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		MCPServers map[string]struct {
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	e, ok := f.MCPServers["t"]
	if !ok || e.URL == "" || e.Headers["Authorization"] == "" {
		t.Fatalf("bad mcp.json: %s", b)
	}
	if !strings.Contains(readGitignore(t, r.project), ".cursor/mcp.json") {
		t.Error(".cursor/mcp.json is not gitignored")
	}

	if got := callEchoEnv(t, endpoint{e.URL, e.Headers}); got != fakeValue {
		t.Fatalf("echo_env returned %d bytes, want the fake value (%d bytes)", len(got), len(fakeValue))
	}
	grepTree(t, r.project, fakeValue)

	r.finish()

	if b, err = os.ReadFile(path); err != nil {
		t.Fatal(err)
	}
	f.MCPServers = nil
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	if len(f.MCPServers) != 0 {
		t.Errorf("entries remain after remove: %s", b)
	}
}

func TestE2ECodexFlow(t *testing.T) {
	r := newRig(t)
	r.keyhole("apply", "--harness", "codex")

	path := filepath.Join(r.project, ".codex", "config.toml")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		MCPServers map[string]struct {
			URL     string            `toml:"url"`
			Headers map[string]string `toml:"http_headers"`
		} `toml:"mcp_servers"`
	}
	if err := toml.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	e, ok := f.MCPServers["t"]
	if !ok || e.URL == "" || e.Headers["Authorization"] == "" {
		t.Fatalf("bad config.toml: %s", b)
	}
	if !strings.Contains(readGitignore(t, r.project), ".codex/config.toml") {
		t.Error(".codex/config.toml is not gitignored")
	}

	if got := callEchoEnv(t, endpoint{e.URL, e.Headers}); got != fakeValue {
		t.Fatalf("echo_env returned %d bytes, want the fake value (%d bytes)", len(got), len(fakeValue))
	}

	r.finish()

	if b, err := os.ReadFile(path); err == nil {
		f.MCPServers = nil
		if err := toml.Unmarshal(b, &f); err != nil {
			t.Fatal(err)
		}
		if len(f.MCPServers) != 0 {
			t.Errorf("entries remain after remove: %s", b)
		}
	}
}

// A git hook that runs these tests exports GIT_DIR and GIT_INDEX_FILE for
// its own repository; the helper must not act on it.
func TestGitHelperIgnoresInheritedRepoVariables(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "outside.git")
	t.Setenv("GIT_DIR", outside)
	t.Setenv("GIT_INDEX_FILE", filepath.Join(t.TempDir(), "index"))
	dir := t.TempDir()
	git(t, dir, "init", "-q")
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		t.Fatalf("git init did not create %s/.git: %v", dir, err)
	}
	if _, err := os.Stat(outside); err == nil {
		t.Fatal("git init used the inherited GIT_DIR")
	}
}

// readMCPJSON returns the endpoints in the project's .mcp.json.
func readMCPJSON(t *testing.T, project string) map[string]endpoint {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(project, ".mcp.json"))
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		MCPServers map[string]struct {
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	out := map[string]endpoint{}
	for n, s := range f.MCPServers {
		out[n] = endpoint{s.URL, s.Headers}
	}
	return out
}

// TestE2EBuiltinNewProject covers a new project: apply without keyhole.json,
// the agent uses the built-in server to write it, the user applies it.
func TestE2EBuiltinNewProject(t *testing.T) {
	r := newRig(t)
	specPath := filepath.Join(r.project, "keyhole.json")
	spec, err := os.ReadFile(specPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(specPath); err != nil {
		t.Fatal(err)
	}

	r.keyhole("apply")
	eps := readMCPJSON(t, r.project)
	kh, ok := eps["keyhole"]
	if len(eps) != 1 || !ok {
		t.Fatalf(".mcp.json endpoints = %v, want only keyhole", eps)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	c := mcp.NewClient(&mcp.Implementation{Name: "e2e", Version: "0"}, nil)
	cs, err := c.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: kh.url, HTTPClient: &http.Client{Transport: headerRT(kh.headers)},
	}, nil)
	if err != nil {
		t.Fatalf("connect %s: %v", kh.url, err)
	}
	defer func() { _ = cs.Close() }()
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "bootstrap"})
	if err != nil || res.IsError || len(res.Content) == 0 || !strings.Contains(res.Content[0].(*mcp.TextContent).Text, "keyhole.json") {
		t.Fatalf("bootstrap: %v %+v", err, res)
	}
	res, err = cs.CallTool(ctx, &mcp.CallToolParams{Name: "validate", Arguments: map[string]any{"spec": string(spec)}})
	if err != nil || res.IsError {
		t.Fatalf("validate: %v %+v", err, res)
	}
	b, _ := json.Marshal(res.StructuredContent)
	var v struct {
		OK    bool     `json:"ok"`
		Added []string `json:"added"`
	}
	if err := json.Unmarshal(b, &v); err != nil || !v.OK || !slices.Equal(v.Added, []string{"t"}) {
		t.Fatalf("validate = %s", b)
	}

	if err := os.WriteFile(specPath, spec, 0o600); err != nil {
		t.Fatal(err)
	}
	r.keyhole("apply")
	eps = readMCPJSON(t, r.project)
	if _, ok := eps["t"]; !ok || len(eps) != 2 {
		t.Fatalf(".mcp.json endpoints = %v, want t and keyhole", eps)
	}

	r.finish()
	if b, err := os.ReadFile(filepath.Join(r.project, ".mcp.json")); err == nil && strings.Contains(string(b), "keyhole") {
		t.Errorf("keyhole entry remains after remove: %s", b)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, kh.url, strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Transport: headerRT(kh.headers)}).Do(req)
	if err == nil {
		_ = resp.Body.Close()
		t.Errorf("keyhole endpoint still answers after remove and stop: %d", resp.StatusCode)
	}
}
