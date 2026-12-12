package approval

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mahe-fi/keyhole/internal/config"
	"github.com/mahe-fi/keyhole/internal/spec"
)

var cfg3 = config.ApprovalConfig{Headless: "deny", MaxDenials: 3}

func writeExe(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "srv")
	if err := os.WriteFile(p, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func secretSpec(cmd string) spec.Server {
	return spec.Server{Command: cmd, Args: []string{"--x"}, Env: map[string]string{"K": "${keyring:tok}"}}
}

func mustReq(t *testing.T, s spec.Server) Request {
	t.Helper()
	r, err := NewRequest("proj-12345678", t.TempDir(), "srv", s)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestApprovedIsRemembered(t *testing.T) {
	f := &Fake{Answer: true}
	g := NewGate(f, cfg3, time.Second)
	r := mustReq(t, secretSpec(writeExe(t, "a")))
	for i := 0; i < 2; i++ {
		if err := g.Check(context.Background(), r, "h1"); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(f.AskedList()); n != 1 {
		t.Fatalf("asked %d", n)
	}
	if l := g.List(); len(l) != 1 || l[0].Server != "srv" || l[0].SpecHash != "h1" || l[0].ExecSHA256 != r.ExecSHA256 {
		t.Fatalf("list %+v", l)
	}
}

func TestSpecChangeReasks(t *testing.T) {
	f := &Fake{Answer: true}
	g := NewGate(f, cfg3, time.Second)
	r := mustReq(t, secretSpec(writeExe(t, "a")))
	_ = g.Check(context.Background(), r, "h1")
	_ = g.Check(context.Background(), r, "h2")
	if n := len(f.AskedList()); n != 2 {
		t.Fatalf("asked %d", n)
	}
}

func TestExecHashChangeReasks(t *testing.T) {
	f := &Fake{Answer: true}
	g := NewGate(f, cfg3, time.Second)
	exe := writeExe(t, "v1")
	s := secretSpec(exe)
	dir := t.TempDir()
	r1, err := NewRequest("p", dir, "srv", s)
	if err != nil {
		t.Fatal(err)
	}
	_ = g.Check(context.Background(), r1, "h")
	if err := os.WriteFile(exe, []byte("v2-tampered"), 0o755); err != nil {
		t.Fatal(err)
	}
	r2, _ := NewRequest("p", dir, "srv", s)
	if r1.ExecSHA256 == r2.ExecSHA256 {
		t.Fatal("hash unchanged")
	}
	_ = g.Check(context.Background(), r2, "h")
	if n := len(f.AskedList()); n != 2 {
		t.Fatalf("asked %d", n)
	}
}

func TestDeniedReturnsErrDenied(t *testing.T) {
	g := NewGate(&Fake{Answer: false}, cfg3, time.Second)
	r := mustReq(t, secretSpec(writeExe(t, "a")))
	if err := g.Check(context.Background(), r, "h"); !errors.Is(err, ErrDenied) {
		t.Fatalf("err %v", err)
	}
}

func TestAutoDenyAfterThree(t *testing.T) {
	f := &Fake{Answer: false}
	g := NewGate(f, cfg3, time.Second)
	r := mustReq(t, secretSpec(writeExe(t, "a")))
	for i := 0; i < 3; i++ {
		if err := g.Check(context.Background(), r, "h"); !errors.Is(err, ErrDenied) {
			t.Fatalf("%d: %v", i, err)
		}
	}
	if err := g.Check(context.Background(), r, "h"); !errors.Is(err, ErrAutoDenied) {
		t.Fatalf("4th: %v", err)
	}
	if n := len(f.AskedList()); n != 3 {
		t.Fatalf("asked %d", n)
	}
	g.Revoke(r.Profile, r.Server)
	f.SetAnswer(true)
	if err := g.Check(context.Background(), r, "h"); err != nil {
		t.Fatalf("after revoke: %v", err)
	}
}

func TestTimeoutAndNoGUINotCountedAsDenial(t *testing.T) {
	r := mustReq(t, secretSpec(writeExe(t, "a")))
	f := &Fake{Block: true}
	g := NewGate(f, config.ApprovalConfig{MaxDenials: 1}, 30*time.Millisecond)
	err := g.Check(context.Background(), r, "h")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err %v", err)
	}
	f.SetErr(ErrNoGUI)
	f.SetBlock(false)
	if err := g.Check(context.Background(), r, "h"); !errors.Is(err, ErrNoGUI) {
		t.Fatalf("err %v", err)
	}
	f.SetErr(nil)
	f.SetAnswer(true)
	if err := g.Check(context.Background(), r, "h"); err != nil {
		t.Fatalf("should not be auto denied: %v", err)
	}
}

func TestConcurrentChecksOneDialog(t *testing.T) {
	f := &Fake{Answer: true, Delay: 100 * time.Millisecond}
	g := NewGate(f, cfg3, 5*time.Second)
	r := mustReq(t, secretSpec(writeExe(t, "a")))
	var wg sync.WaitGroup
	errs := make(chan error, 10)
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- g.Check(context.Background(), r, "h")
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if n := len(f.AskedList()); n != 1 {
		t.Fatalf("asked %d", n)
	}
}

func TestNoRefsNoPrompt(t *testing.T) {
	f := &Fake{Answer: false}
	g := NewGate(f, cfg3, time.Second)
	r := mustReq(t, spec.Server{Command: writeExe(t, "a")})
	if err := g.Check(context.Background(), r, "h"); err != nil {
		t.Fatal(err)
	}
	if len(f.AskedList()) != 0 {
		t.Fatal("asked")
	}
}

func TestRevoke(t *testing.T) {
	f := &Fake{Answer: true}
	g := NewGate(f, cfg3, time.Second)
	r := mustReq(t, secretSpec(writeExe(t, "a")))
	_ = g.Check(context.Background(), r, "h")
	g.Revoke(r.Profile, r.Server)
	if len(g.List()) != 0 {
		t.Fatal("still listed")
	}
	_ = g.Check(context.Background(), r, "h")
	if n := len(f.AskedList()); n != 2 {
		t.Fatalf("asked %d", n)
	}
}

func TestUnpinnableFlag(t *testing.T) {
	dir := t.TempDir()
	npx := filepath.Join(dir, "npx")
	if err := os.WriteFile(npx, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	r, err := NewRequest("p", dir, "s", spec.Server{Command: "npx", Args: []string{"pkg"}})
	if err != nil {
		t.Fatal(err)
	}
	if !r.Unpinnable || r.Executable != npx {
		t.Fatalf("%+v", r)
	}
	r2 := mustReq(t, spec.Server{Command: writeExe(t, "a")})
	if r2.Unpinnable {
		t.Fatal("srv should be pinnable")
	}
}

func TestNewRequestResolution(t *testing.T) {
	proj := t.TempDir()
	sub := filepath.Join(proj, "bin")
	_ = os.MkdirAll(sub, 0o755)
	if err := os.WriteFile(filepath.Join(sub, "tool"), []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	// relative command with separator resolves against cwd (relative to projectDir)
	r, err := NewRequest("p", proj, "s", spec.Server{Command: "./tool", Cwd: "bin"})
	if err != nil {
		t.Fatal(err)
	}
	if r.Executable != filepath.Join(sub, "tool") || r.Cwd != sub || len(r.ExecSHA256) != 64 {
		t.Fatalf("%+v", r)
	}
	// default cwd is projectDir
	r, err = NewRequest("p", proj, "s", spec.Server{Command: "bin/tool"})
	if err != nil || r.Cwd != proj {
		t.Fatalf("%+v %v", r, err)
	}
	if _, err := NewRequest("p", proj, "s", spec.Server{Command: "./missing"}); err == nil {
		t.Fatal("missing should fail")
	}
	if _, err := NewRequest("p", proj, "s", spec.Server{Command: "./bin"}); err == nil {
		t.Fatal("directory should fail")
	}
	h, err := NewRequest("p", proj, "s", spec.Server{URL: "http://x/mcp", Headers: map[string]string{"A": "${keyring:t}"}})
	if err != nil {
		t.Fatal(err)
	}
	if h.Command != "" || h.Executable != "" || h.ExecSHA256 != "" || len(h.Args) != 0 || len(h.Refs) != 1 || h.Refs[0] != "${keyring:t}" {
		t.Fatalf("%+v", h)
	}
}

func TestDialogText(t *testing.T) {
	r := Request{
		Profile: "p", ProjectDir: "/home/u/proj", Server: "srv", Command: "npx",
		Args: []string{"-y", "pkg"}, Cwd: "/home/u/proj", Executable: "/usr/bin/npx",
		ExecSHA256: strings.Repeat("ab", 32), Refs: []string{"${keyring:tok}", "${op://v/i/f}"},
		Unpinnable: true,
	}
	txt := r.DialogText()
	first := strings.SplitN(txt, "\n", 2)[0]
	if first != `keyhole: allow project "/home/u/proj" to run server "srv" with secrets?` {
		t.Fatalf("first line %q", first)
	}
	for _, want := range []string{"npx", "-y", "pkg", "/usr/bin/npx", "abababababab", "${keyring:tok}", "${op://v/i/f}", "WARNING: npx runs code that keyhole cannot pin."} {
		if !strings.Contains(txt, want) {
			t.Errorf("missing %q in\n%s", want, txt)
		}
	}
	if strings.Contains(txt, strings.Repeat("ab", 20)) {
		t.Error("full hash shown")
	}
	r.Unpinnable = false
	if strings.Contains(r.DialogText(), "WARNING") {
		t.Error("unexpected warning")
	}
}

func TestDialogTextSanitizesAndTruncates(t *testing.T) {
	args := []string{"a\x1b[31m\nFAKE LINE\r‮", strings.Repeat("x", 500)}
	for i := 0; i < 30; i++ {
		args = append(args, "z")
	}
	r := Request{ProjectDir: "/p", Server: "s", Command: "c", Args: args, Refs: []string{"${keyring:t}"}, Unpinnable: true}
	txt := r.DialogText()
	for _, l := range strings.Split(txt, "\n") {
		if strings.HasPrefix(l, "FAKE LINE") {
			t.Fatalf("injected line: %q", txt)
		}
		if len([]rune(l)) > 260 {
			t.Fatalf("long line %d", len([]rune(l)))
		}
	}
	for _, c := range txt {
		if c != '\n' && (c < 0x20 || c == 0x7f || c == 0x202e) {
			t.Fatalf("control char %U", c)
		}
	}
	if !strings.Contains(txt, "… (+") || !strings.Contains(txt, "WARNING") {
		t.Fatalf("truncation marker/warning missing:\n%s", txt)
	}
}

func TestCLIQueue(t *testing.T) {
	q := NewCLIQueue()
	g := NewGate(q, cfg3, 2*time.Second)
	r := mustReq(t, secretSpec(writeExe(t, "a")))
	done := make(chan error, 1)
	go func() { done <- g.Check(context.Background(), r, "h") }()
	var p []PendingEntry
	for i := 0; i < 200 && len(p) == 0; i++ {
		time.Sleep(10 * time.Millisecond)
		p = g.Pending()
	}
	if len(p) != 1 || len(p[0].ID) != 8 || p[0].Request.Server != "srv" {
		t.Fatalf("pending %+v", p)
	}
	if err := q.Approve(p[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if len(g.Pending()) != 0 {
		t.Fatal("still pending")
	}
	if err := q.Approve("nope"); err == nil {
		t.Fatal("unknown id should error")
	}
	// deny path
	r2 := mustReq(t, secretSpec(writeExe(t, "b")))
	go func() { done <- g.Check(context.Background(), r2, "h") }()
	p = nil
	for i := 0; i < 200 && len(p) == 0; i++ {
		time.Sleep(10 * time.Millisecond)
		p = g.Pending()
	}
	if err := q.Deny(p[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, ErrDenied) {
		t.Fatalf("err %v", err)
	}
}
