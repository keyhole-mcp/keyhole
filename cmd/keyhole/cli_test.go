package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/keyhole-mcp/keyhole/internal/approval"
	"github.com/keyhole-mcp/keyhole/internal/config"
	"github.com/keyhole-mcp/keyhole/internal/control"
	"github.com/keyhole-mcp/keyhole/internal/daemon"
	"github.com/keyhole-mcp/keyhole/internal/paths"
	"github.com/keyhole-mcp/keyhole/internal/profile"
	"github.com/keyhole-mcp/keyhole/internal/secrets"
	"github.com/keyhole-mcp/keyhole/internal/testutil"
)

const secretValue = "S3CRET-VALUE-XYZ"

type cliEnv struct {
	t       *testing.T
	dirs    paths.Dirs
	exe     string
	project string
}

func newCLIEnv(t *testing.T) *cliEnv {
	t.Helper()
	rt := testutil.ShortTempDir(t, "khc") // short: unix socket path limit
	e := &cliEnv{
		t:       t,
		dirs:    paths.Dirs{Config: t.TempDir(), State: t.TempDir(), Runtime: filepath.Join(rt, "run")},
		project: t.TempDir(),
	}
	prev := defaultDirs
	defaultDirs = func() (paths.Dirs, error) { return e.dirs, nil }
	t.Cleanup(func() { defaultDirs = prev })
	return e
}

// startDaemon runs an in-process daemon whose approver answers answer.
func (e *cliEnv) startDaemon(answer bool) {
	e.t.Helper()
	e.exe = testutil.BuildTestServer(e.t)
	cfg, err := config.Load(filepath.Join(e.t.TempDir(), "none.toml"))
	if err != nil {
		e.t.Fatal(err)
	}
	cfg.Listen = "127.0.0.1:0"
	cfg.Notifications.Desktop = false // tests never notify the real desktop
	prov := &secrets.Fake{SchemeName: "keyring", Values: map[string]string{"tok": secretValue}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- daemon.Run(ctx, cfg, e.dirs, daemon.Overrides{
			Approver:  &approval.Fake{Answer: answer},
			Providers: []secrets.Provider{prov},
			Logger:    slog.New(slog.NewJSONHandler(&bytes.Buffer{}, nil)),
		})
	}()
	client := control.NewClient(e.dirs.SocketPath())
	deadline := time.Now().Add(10 * time.Second)
	for {
		_, err := client.Status()
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			e.t.Fatalf("daemon not ready: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	e.t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				e.t.Errorf("daemon: %v", err)
			}
		case <-time.After(15 * time.Second):
			e.t.Error("daemon did not stop")
		}
	})
}

// writeSpec writes keyhole.json with one server "gh" that needs a secret.
func (e *cliEnv) writeSpec() {
	e.t.Helper()
	f := map[string]any{"mcpServers": map[string]any{
		"gh": map[string]any{"command": e.exe, "env": map[string]string{"TOK": "${keyring:tok}"}},
	}}
	b, _ := json.Marshal(f)
	if err := os.WriteFile(filepath.Join(e.project, "keyhole.json"), b, 0o600); err != nil {
		e.t.Fatal(err)
	}
}

// run executes the CLI with args and returns stdout, stderr and the error.
func (e *cliEnv) run(args ...string) (string, string, error) {
	return runCLI(strings.NewReader(""), args...)
}

func runCLI(stdin *strings.Reader, args ...string) (string, string, error) {
	var out, errb bytes.Buffer
	cmd := newRootCmd()
	cmd.SetOut(&out)
	cmd.SetErr(&errb)
	cmd.SetIn(stdin)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), errb.String(), err
}

func TestApplyWritesMcpJsonAndGitignore(t *testing.T) {
	e := newCLIEnv(t)
	e.startDaemon(true)
	e.writeSpec()
	out, errs, err := e.run("apply", "--project", e.project)
	if err != nil {
		t.Fatalf("apply: %v\n%s", err, errs)
	}
	if !strings.HasPrefix(out, "✓ gh  http://127.0.0.1:") || !strings.HasSuffix(strings.TrimSpace(out), "/mcp") {
		t.Fatalf("out = %q", out)
	}
	b, err := os.ReadFile(filepath.Join(e.project, ".mcp.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "Bearer ") || strings.Contains(string(b), secretValue) {
		t.Fatalf(".mcp.json = %s", b)
	}
	gi, err := os.ReadFile(filepath.Join(e.project, ".gitignore"))
	if err != nil || !strings.Contains(string(gi), ".mcp.json") {
		t.Fatalf(".gitignore = %q, %v", gi, err)
	}
}

func TestApplyExitCodeDenied(t *testing.T) {
	e := newCLIEnv(t)
	e.startDaemon(false)
	e.writeSpec()
	out, _, err := e.run("apply", "--project", e.project)
	if got := exitCode(err); got != 2 {
		t.Fatalf("exit = %d, err = %v", got, err)
	}
	if !strings.Contains(out, "✗ gh  denied") {
		t.Fatalf("out = %q", out)
	}
	// Later approval must work without re-apply: the entry is already written.
	if _, err := os.Stat(filepath.Join(e.project, ".mcp.json")); err != nil {
		t.Fatal(err)
	}
}

func TestApplyQuietSilencesServerLines(t *testing.T) {
	e := newCLIEnv(t)
	e.startDaemon(true)
	e.writeSpec()
	out, _, err := e.run("apply", "-q", "--project", e.project)
	if err != nil || out != "" {
		t.Fatalf("out = %q, err = %v", out, err)
	}
}

func TestApplyCodexWritesConfigAndWarns(t *testing.T) {
	e := newCLIEnv(t)
	e.startDaemon(true)
	e.writeSpec()
	_, errs, err := e.run("apply", "--harness", "codex", "-q", "--project", e.project)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(e.project, ".codex", "config.toml")); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(errs, "warning: Codex only reads") {
		t.Fatalf("stderr = %q", errs)
	}
}

func TestApplyAndRemoveCursor(t *testing.T) {
	e := newCLIEnv(t)
	e.startDaemon(true)
	e.writeSpec()
	if _, _, err := e.run("apply", "--harness", "cursor", "--project", e.project); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(e.project, ".cursor", "mcp.json")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"gh"`) {
		t.Fatalf(".cursor/mcp.json has no gh: %s", b)
	}
	if _, err := os.Stat(filepath.Join(e.project, ".mcp.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf(".mcp.json: %v", err)
	}
	if _, _, err := e.run("remove", "--project", e.project); err != nil {
		t.Fatal(err)
	}
	if b, err = os.ReadFile(path); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), `"gh"`) {
		t.Fatalf(".cursor/mcp.json still has gh: %s", b)
	}
}

func (e *cliEnv) mkdir(name string) {
	e.t.Helper()
	if err := os.Mkdir(filepath.Join(e.project, name), 0o755); err != nil {
		e.t.Fatal(err)
	}
}

func (e *cliEnv) exists(name string) bool {
	_, err := os.Stat(filepath.Join(e.project, name))
	return err == nil
}

func TestApplyAutoDetectsHarness(t *testing.T) {
	for _, c := range []struct{ dir, want string }{
		{".claude", ".mcp.json"},
		{".codex", ".codex/config.toml"},
		{".cursor", ".cursor/mcp.json"},
	} {
		t.Run(c.dir, func(t *testing.T) {
			e := newCLIEnv(t)
			e.startDaemon(true)
			e.writeSpec()
			e.mkdir(c.dir)
			_, errs, err := e.run("apply", "--project", e.project)
			if err != nil {
				t.Fatal(err)
			}
			for _, f := range []string{".mcp.json", ".codex/config.toml", ".cursor/mcp.json"} {
				if e.exists(f) != (f == c.want) {
					t.Errorf("%s exists = %v", f, e.exists(f))
				}
			}
			if !strings.Contains(errs, "found in the project") {
				t.Errorf("stderr = %q", errs)
			}
		})
	}
}

func TestApplyAutoFallsBackToClaudeCode(t *testing.T) {
	e := newCLIEnv(t)
	e.startDaemon(true)
	e.writeSpec()
	_, errs, err := e.run("apply", "--harness", "auto", "--project", e.project)
	if err != nil {
		t.Fatal(err)
	}
	if !e.exists(".mcp.json") || !strings.Contains(errs, "harness: claude-code (default, none found)") {
		t.Fatalf("stderr = %q", errs)
	}
}

// read returns the content of a file in the project.
func (e *cliEnv) read(name string) string {
	e.t.Helper()
	b, err := os.ReadFile(filepath.Join(e.project, name))
	if err != nil {
		e.t.Fatal(err)
	}
	return string(b)
}

func (e *cliEnv) write(name, content string) {
	e.t.Helper()
	p := filepath.Join(e.project, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		e.t.Fatal(err)
	}
}

// apply runs a quiet apply that must succeed.
func (e *cliEnv) apply(args ...string) {
	e.t.Helper()
	if _, errs, err := e.run(append([]string{"apply", "-q", "--project", e.project}, args...)...); err != nil {
		e.t.Fatalf("apply %v: %v\n%s", args, err, errs)
	}
}

func TestApplySeveralHarnesses(t *testing.T) {
	for _, args := range [][]string{
		{"--harness", "claude-code", "--harness", "cursor"},
		{"--harness", "cursor,claude-code,cursor"},
	} {
		e := newCLIEnv(t)
		e.startDaemon(true)
		e.writeSpec()
		e.apply(args...)
		for _, f := range []string{".mcp.json", ".cursor/mcp.json"} {
			if !strings.Contains(e.read(f), `"gh"`) {
				t.Errorf("%v: no gh in %s", args, f)
			}
			if !strings.Contains(e.read(".gitignore"), "/"+f+"\n") {
				t.Errorf("%v: %s not gitignored", args, f)
			}
		}
		if e.exists(".codex") {
			t.Errorf("%v: codex written", args)
		}
		// remove cleans every file.
		if _, _, err := e.run("remove", "-q", "--project", e.project); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(e.read(".mcp.json"), `"gh"`) || strings.Contains(e.read(".cursor/mcp.json"), `"gh"`) {
			t.Errorf("%v: entries remain after remove", args)
		}
	}
}

func TestApplyAutoWritesEveryDetectedHarness(t *testing.T) {
	e := newCLIEnv(t)
	e.startDaemon(true)
	e.writeSpec()
	e.write(".mcp.json", `{"mcpServers":{"mine":{"command":"x"}}}`)
	e.mkdir(".codex")
	_, errs, err := e.run("apply", "--project", e.project)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(e.read(".mcp.json"), `"gh"`) || !strings.Contains(e.read(".codex/config.toml"), "gh") || e.exists(".cursor") {
		t.Fatal("want claude-code and codex written, not cursor")
	}
	if !strings.Contains(errs, "claude-code (found in the project), codex (found in the project)") {
		t.Fatalf("stderr = %q", errs)
	}
}

// An apply with --harness adds to the project's harnesses, and auto keeps
// all of them up to date, detected or not.
func TestApplyAutoKeepsHarnesses(t *testing.T) {
	e := newCLIEnv(t)
	e.startDaemon(true)
	e.writeSpec()
	e.apply("--harness", "codex")
	e.apply("--harness", "claude-code")
	if err := os.RemoveAll(filepath.Join(e.project, ".codex")); err != nil {
		t.Fatal(err)
	}
	e.mkdir(".cursor")
	_, errs, err := e.run("apply", "--project", e.project)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{".mcp.json", ".codex/config.toml", ".cursor/mcp.json"} {
		if !e.exists(f) {
			t.Errorf("%s not written", f)
		}
	}
	if !strings.Contains(errs, "codex (applied before)") || !strings.Contains(errs, "cursor (found in the project)") {
		t.Errorf("stderr = %q", errs)
	}
	if _, errs, err = e.run("apply", "-q", "--project", e.project); err != nil || strings.Contains(errs, "harness") {
		t.Errorf("quiet: stderr = %q, %v", errs, err)
	}
}

// Names keyhole manages in one harness's file say nothing about another's.
func TestApplyOtherHarnessKeepsForeignEntries(t *testing.T) {
	e := newCLIEnv(t)
	e.startDaemon(true)
	e.writeSpec()
	e.apply("--harness", "claude-code")
	mine := `{"mcpServers":{"gh":{"command":"mine"}}}`
	e.write(".cursor/mcp.json", mine)
	before := e.read(".mcp.json")
	_, _, err := e.run("apply", "--harness", "cursor", "--project", e.project)
	if exitCode(err) != 1 || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("err = %v", err)
	}
	if e.read(".cursor/mcp.json") != mine || e.read(".mcp.json") != before {
		t.Fatal("a file changed")
	}

	// The failed apply does not make cursor a harness of the project.
	st, _, err := e.run("status", "--json")
	if err != nil || strings.Contains(st, "cursor") {
		t.Fatalf("status = %q, %v", st, err)
	}

	// A server dropped from the spec is not deleted from the user's file.
	if err := os.Remove(filepath.Join(e.project, "keyhole.json")); err != nil {
		t.Fatal(err)
	}
	e.apply()
	if s := e.read(".cursor/mcp.json"); !strings.Contains(s, "mine") {
		t.Fatalf("user's entry lost: %s", s)
	}
}

// With several harnesses, one that cannot be written leaves all untouched.
func TestApplySeveralAllOrNothing(t *testing.T) {
	e := newCLIEnv(t)
	e.startDaemon(true)
	e.writeSpec()
	e.write(".cursor/mcp.json", "{not json")
	_, _, err := e.run("apply", "--harness", "claude-code,codex,cursor", "--project", e.project)
	if exitCode(err) != 1 || !strings.Contains(err.Error(), filepath.Join(".cursor", "mcp.json")) {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(err.Error(), "no harness file was changed") || !strings.Contains(err.Error(), "--harness") {
		t.Errorf("no way out in the error: %v", err)
	}
	if e.exists(".mcp.json") {
		t.Error(".mcp.json left behind")
	}
	// Not even the directory, or auto would find codex next time.
	if e.exists(".codex") {
		t.Error(".codex left behind")
	}
	if e.read(".cursor/mcp.json") != "{not json" {
		t.Error("unparseable file changed")
	}
}

func TestOutNeedsOneHarness(t *testing.T) {
	e := newCLIEnv(t)
	e.startDaemon(true)
	e.writeSpec()
	out := filepath.Join(e.project, "x.json")
	_, _, err := e.run("apply", "--harness", "claude-code,cursor", "--out", out, "--project", e.project)
	if exitCode(err) != 1 || !strings.Contains(err.Error(), "--out") {
		t.Fatalf("apply err = %v", err)
	}
	if st, _, err := e.run("status", "--json"); err != nil || strings.Contains(st, "gh") {
		t.Fatalf("registered anyway: %q, %v", st, err)
	}
	e.apply("--harness", "claude-code,cursor")
	if _, _, err := e.run("remove", "--out", out, "--project", e.project); exitCode(err) != 1 || !strings.Contains(err.Error(), "--out") {
		t.Fatalf("remove err = %v", err)
	}
	if !strings.Contains(e.read(".mcp.json"), `"gh"`) {
		t.Fatal("entries removed")
	}
}

// A daemon still running from before an upgrade does not report harnesses:
// apply and remove must stop instead of losing track of the entries.
func TestOldDaemonIsRefused(t *testing.T) {
	e := newCLIEnv(t)
	e.exe = "/bin/true"
	e.writeSpec()
	id, err := profile.ID(e.project)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(e.dirs.SocketPath()), 0o700); err != nil {
		t.Fatal(err)
	}
	l, err := (&net.ListenConfig{}).Listen(context.Background(), "unix", e.dirs.SocketPath())
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("%s %s sent to the old daemon", r.Method, r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[{"id":"` + id + `","harness":"claude-code","managed":["gh"]}]`))
	})}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })
	for _, args := range [][]string{{"apply"}, {"apply", "--harness", "cursor"}, {"remove"}} {
		_, _, err := e.run(append(args, "--project", e.project)...)
		if exitCode(err) != 1 || !strings.Contains(err.Error(), "restart") {
			t.Errorf("%v: err = %v", args, err)
		}
	}
}

func TestApplyEmptyHarness(t *testing.T) {
	e := newCLIEnv(t)
	e.startDaemon(true)
	e.writeSpec()
	if _, _, err := e.run("apply", "--harness", "", "--project", e.project); exitCode(err) != 1 {
		t.Fatalf("err = %v", err)
	}
}

func TestApplyForeignEntryExit1(t *testing.T) {
	e := newCLIEnv(t)
	e.startDaemon(true)
	e.writeSpec()
	pre := `{"mcpServers":{"gh":{"command":"mine"}}}`
	if err := os.WriteFile(filepath.Join(e.project, ".mcp.json"), []byte(pre), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, err := e.run("apply", "--project", e.project)
	if exitCode(err) != 1 || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("err = %v (code %d)", err, exitCode(err))
	}
}

func TestApplyInvalidSpecExit1(t *testing.T) {
	e := newCLIEnv(t)
	if err := os.WriteFile(filepath.Join(e.project, "keyhole.json"), []byte(`{"mcpServers":{"a b":{"command":"x"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, err := e.run("apply", "--project", e.project)
	if exitCode(err) != 1 || strings.Contains(err.Error(), "keyhole service install") {
		t.Fatalf("err = %v", err)
	}
}

func TestApplyDaemonDownMessage(t *testing.T) {
	e := newCLIEnv(t)
	e.exe = "x"
	e.writeSpec()
	_, _, err := e.run("apply", "--project", e.project)
	if !errors.Is(err, control.ErrDaemonDown) || exitCode(err) != 1 {
		t.Fatalf("err = %v", err)
	}
	msg := err.Error()
	if strings.Contains(msg, "\n") || !strings.Contains(msg, "keyhole service install") {
		t.Fatalf("msg = %q", msg)
	}
}

func TestRemoveCleansHarnessFile(t *testing.T) {
	e := newCLIEnv(t)
	e.startDaemon(true)
	e.writeSpec()
	if _, _, err := e.run("apply", "--project", e.project); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.run("remove", "--project", e.project); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(e.project, ".mcp.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), `"gh"`) {
		t.Fatalf(".mcp.json still has gh: %s", b)
	}
	st, _, err := e.run("status", "--json")
	if err != nil || strings.Contains(st, "gh") {
		t.Fatalf("status = %q, %v", st, err)
	}
	if _, _, err := e.run("remove", "--project", e.project); err == nil || exitCode(err) != 1 {
		t.Fatalf("second remove err = %v", err)
	}
}

func TestStatusPruneApprovals(t *testing.T) {
	e := newCLIEnv(t)
	e.startDaemon(true)
	e.writeSpec()
	if _, _, err := e.run("apply", "--project", e.project); err != nil {
		t.Fatal(err)
	}
	out, _, err := e.run("status", "--flush-secrets")
	if err != nil || !strings.Contains(out, "gh") {
		t.Fatalf("status = %q, %v", out, err)
	}
	var js control.StatusResponse
	out, _, err = e.run("status", "--json")
	if err != nil || json.Unmarshal([]byte(out), &js) != nil || len(js.Profiles) != 1 {
		t.Fatalf("status json = %q, %v", out, err)
	}
	out, _, err = e.run("approvals", "list")
	if err != nil || !strings.Contains(out, "gh") {
		t.Fatalf("approvals = %q, %v", out, err)
	}
	if _, _, err := e.run("approvals", "revoke", "gh", "--project", e.project); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.run("prune"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.run("approve", "nope"); err == nil {
		t.Fatal("approve of unknown id should fail")
	}
}

func TestSecretSetRefusesNonTTYWithoutStdin(t *testing.T) {
	e := newCLIEnv(t)
	_, _, err := runCLI(strings.NewReader("value\n"), "secret", "set", "acct")
	if err == nil || !strings.Contains(err.Error(), "--stdin") {
		t.Fatalf("err = %v", err)
	}
	_ = e
}

func TestSecretSetStdinStripsOneNewline(t *testing.T) {
	var gotAcct, gotVal string
	prev := keyringSet
	keyringSet = func(a, v string) error { gotAcct, gotVal = a, v; return nil }
	t.Cleanup(func() { keyringSet = prev })
	out, errs, err := runCLI(strings.NewReader("pw\n"), "secret", "set", "acct", "--stdin")
	if err != nil {
		t.Fatal(err)
	}
	if gotAcct != "acct" || gotVal != "pw" {
		t.Fatalf("got %q %q", gotAcct, gotVal)
	}
	if strings.Contains(out+errs, "pw") {
		t.Fatalf("value echoed: %q %q", out, errs)
	}
	if _, _, err := runCLI(strings.NewReader("\n"), "secret", "set", "acct", "--stdin"); err == nil {
		t.Fatal("empty value should fail")
	}
}

func TestSecretTestNeverPrintsValue(t *testing.T) {
	prov := &secrets.Fake{SchemeName: "keyring",
		Values: map[string]string{"tok": secretValue}}
	prevB := buildResolver
	buildResolver = func(config.Config) (*secrets.Resolver, error) {
		return secrets.NewResolver([]secrets.Provider{prov}, time.Minute, nil), nil
	}
	t.Cleanup(func() { buildResolver = prevB })
	newCLIEnv(t)
	for _, ref := range []string{"${keyring:tok}", "keyring:tok"} {
		out, errs, err := runCLI(strings.NewReader(""), "secret", "test", ref)
		if err != nil {
			t.Fatal(err)
		}
		if out != "ok ("+strconv.Itoa(len(secretValue))+" bytes)\n" || strings.Contains(out+errs, secretValue) {
			t.Fatalf("out = %q err = %q", out, errs)
		}
	}
	_, _, err := runCLI(strings.NewReader(""), "secret", "test", "keyring:missing")
	if err == nil || strings.Contains(err.Error(), secretValue) {
		t.Fatalf("err = %v", err)
	}
}

func TestSecretTestSet(t *testing.T) {
	prov := &secrets.Fake{SchemeName: "op-env",
		Sets: map[string]map[string]string{"envid": {"A": secretValue, "B": "x"}}}
	prevB := buildResolver
	buildResolver = func(config.Config) (*secrets.Resolver, error) {
		return secrets.NewResolver([]secrets.Provider{prov}, time.Minute, nil), nil
	}
	t.Cleanup(func() { buildResolver = prevB })
	newCLIEnv(t)
	out, _, err := runCLI(strings.NewReader(""), "secret", "test", "op-env:envid")
	if err != nil || out != "ok (2 variables)\n" {
		t.Fatalf("out = %q, err = %v", out, err)
	}
}

func TestTrimOneNewline(t *testing.T) {
	for in, want := range map[string]string{"pw\n": "pw", "pw\r\n": "pw", "pw\n\n": "pw\n", "pw": "pw", "": ""} {
		if got := trimOneNewline(in); got != want {
			t.Errorf("trimOneNewline(%q) = %q, want %q", in, got, want)
		}
	}
}

// The token file is written only after it is gitignored: a .gitignore
// failure leaves no token file behind, and a rerun after fixing it works.
func TestApplyGitignoreFailureWritesNoTokenFile(t *testing.T) {
	e := newCLIEnv(t)
	e.startDaemon(true)
	e.writeSpec()
	gi := filepath.Join(e.project, ".gitignore")
	if err := os.Mkdir(gi, 0o700); err != nil { // unreadable as a file
		t.Fatal(err)
	}
	if _, _, err := e.run("apply", "--project", e.project); err == nil || exitCode(err) != 1 {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(e.project, ".mcp.json")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf(".mcp.json written although it could not be gitignored (stat err = %v)", err)
	}
	if _, _, err := e.run("apply", "--project", e.project); err != nil && strings.Contains(err.Error(), "--force") {
		t.Fatalf("rerun hit foreign entry: %v", err)
	}
	if err := os.Remove(gi); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.run("apply", "--project", e.project); err != nil {
		t.Fatalf("rerun: %v", err)
	}
}

func TestApplySetHarnessesFailureRollsBack(t *testing.T) {
	e := newCLIEnv(t)
	e.startDaemon(true)
	e.writeSpec()
	prev := setHarnesses
	setHarnesses = func(*control.Client, string, map[string][]string) error { return errors.New("boom") }
	_, _, err := e.run("apply", "--project", e.project)
	setHarnesses = prev
	if exitCode(err) != 1 || !strings.Contains(err.Error(), "rerun") {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(e.project, ".mcp.json")); !os.IsNotExist(err) {
		t.Fatalf(".mcp.json should be rolled back, stat err = %v", err)
	}
	if _, _, err := e.run("apply", "--project", e.project); err != nil {
		t.Fatalf("rerun: %v", err)
	}
}

func TestRemoveWriteFailureKeepsProfile(t *testing.T) {
	e := newCLIEnv(t)
	e.startDaemon(true)
	e.writeSpec()
	if _, _, err := e.run("apply", "--project", e.project); err != nil {
		t.Fatal(err)
	}
	mcp := filepath.Join(e.project, ".mcp.json")
	if err := os.WriteFile(mcp, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.run("remove", "--project", e.project); err == nil || exitCode(err) != 1 {
		t.Fatalf("err = %v", err)
	}
	out, _, _ := e.run("status", "--json")
	if !strings.Contains(out, `"gh"`) {
		t.Fatalf("profile should still exist: %s", out)
	}
}

func TestRemoveMissingHarnessFileWarns(t *testing.T) {
	e := newCLIEnv(t)
	e.startDaemon(true)
	e.writeSpec()
	if _, _, err := e.run("apply", "--project", e.project); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(e.project, ".mcp.json")); err != nil {
		t.Fatal(err)
	}
	_, errs, err := e.run("remove", "-q", "--project", e.project)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(errs, "warning: ") || !strings.Contains(errs, "not found") || !strings.Contains(errs, "gh") {
		t.Fatalf("stderr = %q", errs)
	}
}

func TestDaemonCommandExitsCleanlyOnCancel(t *testing.T) {
	e := newCLIEnv(t)
	cfgPath := filepath.Join(e.dirs.Config, "config.toml")
	// desktop = false: tests never notify the real desktop.
	if err := os.WriteFile(cfgPath, []byte("listen = \"127.0.0.1:0\"\n[notifications]\ndesktop = false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cmd := newRootCmd()
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs([]string{"daemon", "--config", cfgPath})
	done := make(chan error, 1)
	go func() { done <- cmd.ExecuteContext(ctx) }()
	client := control.NewClient(e.dirs.SocketPath())
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := client.Status(); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("daemon not ready")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if exitCode(err) != 0 {
			t.Fatalf("err = %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("daemon did not stop")
	}
}

// initGitRepo creates a git repository in a new directory and returns its
// path, with symlinks resolved. It skips the test when git is missing.
func initGitRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "git", "-C", dir, "init", "-q")
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GIT_") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	return dir
}

// A harness file written outside the project into another repository is
// ignored through that repository's info/exclude, not its .gitignore.
func TestApplyOutInOtherRepoIsExcluded(t *testing.T) {
	e := newCLIEnv(t)
	e.startDaemon(true)
	e.writeSpec()
	other := initGitRepo(t)
	out := filepath.Join(other, "tools", ".mcp.json")
	_, errs, err := e.run("apply", "--project", e.project, "--out", out)
	if err != nil {
		t.Fatalf("apply: %v\n%s", err, errs)
	}
	exclude := filepath.Join(other, ".git", "info", "exclude")
	b, err := os.ReadFile(exclude)
	if err != nil || !strings.Contains(string(b), "\n/tools/.mcp.json\n") {
		t.Fatalf("exclude = %q, %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(other, ".gitignore")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("other repo's .gitignore touched: %v", err)
	}
	if _, err := os.Stat(filepath.Join(e.project, ".gitignore")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("project .gitignore touched: %v", err)
	}
	if !strings.Contains(errs, exclude) || strings.Contains(errs, "warning") {
		t.Fatalf("stderr = %q", errs)
	}
	// Quiet and unchanged: nothing printed.
	if _, errs, err := e.run("apply", "-q", "--project", e.project, "--out", out); err != nil || errs != "" {
		t.Fatalf("rerun: err=%v stderr=%q", err, errs)
	}
}

func TestApplyOutOutsideAnyRepoWarns(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	e := newCLIEnv(t)
	e.startDaemon(true)
	e.writeSpec()
	out := filepath.Join(t.TempDir(), ".mcp.json")
	_, errs, err := e.run("apply", "-q", "--project", e.project, "--out", out)
	if err != nil {
		t.Fatalf("apply: %v\n%s", err, errs)
	}
	if !strings.Contains(errs, "warning: "+out+" is outside the project and not in a git repository") {
		t.Fatalf("stderr = %q", errs)
	}
}

// When git cannot answer for the repository outside the project (here it
// refuses it as unsafe), apply warns and still writes the file.
func TestApplyOutGitFailureWarns(t *testing.T) {
	e := newCLIEnv(t)
	e.startDaemon(true)
	e.writeSpec()
	bin := t.TempDir()
	script := "#!/bin/sh\necho 'fatal: detected dubious ownership' >&2\nexit 128\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	out := filepath.Join(t.TempDir(), ".mcp.json")
	_, errs, err := e.run("apply", "-q", "--project", e.project, "--out", out)
	if err != nil {
		t.Fatalf("apply: %v\n%s", err, errs)
	}
	if !strings.Contains(errs, "warning: could not make git ignore "+out) || !strings.Contains(errs, "dubious ownership") {
		t.Fatalf("stderr = %q", errs)
	}
	if _, err := os.Stat(out); err != nil {
		t.Fatal(err)
	}
}

// mcpJSONServers returns the server entries of the project's .mcp.json.
func (e *cliEnv) mcpJSONServers() map[string]map[string]any {
	e.t.Helper()
	b, err := os.ReadFile(filepath.Join(e.project, ".mcp.json"))
	if err != nil {
		e.t.Fatal(err)
	}
	var f struct {
		MCPServers map[string]map[string]any `json:"mcpServers"`
	}
	if err := json.Unmarshal(b, &f); err != nil {
		e.t.Fatalf(".mcp.json: %v\n%s", err, b)
	}
	return f.MCPServers
}

func TestApplyWithoutSpecEmitsOnlyBuiltin(t *testing.T) {
	e := newCLIEnv(t)
	e.startDaemon(true)
	out, errs, err := e.run("apply", "--project", e.project)
	if err != nil {
		t.Fatalf("apply: %v\n%s", err, errs)
	}
	if !strings.HasPrefix(out, "✓ keyhole  http://127.0.0.1:") {
		t.Fatalf("out = %q", out)
	}
	srv := e.mcpJSONServers()
	kh, ok := srv["keyhole"]
	if len(srv) != 1 || !ok || !strings.HasSuffix(kh["url"].(string), "/keyhole/mcp") ||
		!strings.Contains(string(mustJSON(t, kh["headers"])), "Bearer ") {
		t.Fatalf(".mcp.json servers = %v", srv)
	}
	if _, err := os.Stat(filepath.Join(e.project, "keyhole.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("keyhole.json created: %v", err)
	}
	gi, err := os.ReadFile(filepath.Join(e.project, ".gitignore"))
	if err != nil || !strings.Contains(string(gi), ".mcp.json") {
		t.Fatalf(".gitignore = %q, %v", gi, err)
	}
}

func TestApplyExplicitMissingInFails(t *testing.T) {
	e := newCLIEnv(t)
	_, _, err := e.run("apply", "--project", e.project, "--in", filepath.Join(e.project, "nope.json"))
	if exitCode(err) != 1 || !strings.Contains(err.Error(), "read spec") {
		t.Fatalf("err = %v", err)
	}
}

func TestApplyEmitsBuiltinNextToServers(t *testing.T) {
	e := newCLIEnv(t)
	e.startDaemon(true)
	e.writeSpec()
	if _, errs, err := e.run("apply", "--project", e.project); err != nil {
		t.Fatalf("apply: %v\n%s", err, errs)
	}
	srv := e.mcpJSONServers()
	if _, ok := srv["gh"]; !ok || len(srv) != 2 {
		t.Fatalf(".mcp.json servers = %v", srv)
	}
	if _, ok := srv["keyhole"]; !ok {
		t.Fatalf(".mcp.json servers = %v", srv)
	}
}

func TestApplyReservedNameExit1(t *testing.T) {
	e := newCLIEnv(t)
	if err := os.WriteFile(filepath.Join(e.project, "keyhole.json"), []byte(`{"mcpServers":{"keyhole":{"command":"x"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, err := e.run("apply", "--project", e.project)
	if exitCode(err) != 1 || !strings.Contains(err.Error(), "reserved") {
		t.Fatalf("err = %v", err)
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestApplyWithoutSpecSaysSo(t *testing.T) {
	e := newCLIEnv(t)
	e.startDaemon(true)
	_, errs, err := e.run("apply", "-q", "--project", e.project)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(errs, "no keyhole.json") || !strings.Contains(errs, "built-in keyhole server") {
		t.Fatalf("stderr = %q", errs)
	}
}
