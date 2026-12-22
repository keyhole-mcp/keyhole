package approval

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/keyhole-mcp/keyhole/internal/config"
	"github.com/keyhole-mcp/keyhole/internal/spec"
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
		if err := g.Check(context.Background(), r); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(f.AskedList()); n != 1 {
		t.Fatalf("asked %d", n)
	}
	if l := g.List(); len(l) != 1 || l[0].Server != "srv" || l[0].SpecHash != r.SpecHash || r.SpecHash == "" || l[0].ExecSHA256 != r.ExecSHA256 {
		t.Fatalf("list %+v", l)
	}
}

func TestSpecChangeReasks(t *testing.T) {
	f := &Fake{Answer: true}
	g := NewGate(f, cfg3, time.Second)
	r := mustReq(t, secretSpec(writeExe(t, "a")))
	_ = g.Check(context.Background(), r)
	r2 := r
	r2.SpecHash = "other"
	_ = g.Check(context.Background(), r2)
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
	_ = g.Check(context.Background(), r1)
	if err := os.WriteFile(exe, []byte("v2-tampered"), 0o755); err != nil {
		t.Fatal(err)
	}
	r2, _ := NewRequest("p", dir, "srv", s)
	if r1.ExecSHA256 == r2.ExecSHA256 {
		t.Fatal("hash unchanged")
	}
	_ = g.Check(context.Background(), r2)
	if n := len(f.AskedList()); n != 2 {
		t.Fatalf("asked %d", n)
	}
}

func TestDeniedReturnsErrDenied(t *testing.T) {
	g := NewGate(&Fake{Answer: false}, cfg3, time.Second)
	r := mustReq(t, secretSpec(writeExe(t, "a")))
	if err := g.Check(context.Background(), r); !errors.Is(err, ErrDenied) {
		t.Fatalf("err %v", err)
	}
}

func TestAutoDenyAfterThree(t *testing.T) {
	f := &Fake{Answer: false}
	g := NewGate(f, cfg3, time.Second)
	r := mustReq(t, secretSpec(writeExe(t, "a")))
	for i := 0; i < 3; i++ {
		if err := g.Check(context.Background(), r); !errors.Is(err, ErrDenied) {
			t.Fatalf("%d: %v", i, err)
		}
	}
	if err := g.Check(context.Background(), r); !errors.Is(err, ErrAutoDenied) {
		t.Fatalf("4th: %v", err)
	}
	if n := len(f.AskedList()); n != 3 {
		t.Fatalf("asked %d", n)
	}
	g.Revoke(r.Profile, r.Server)
	f.SetAnswer(true)
	if err := g.Check(context.Background(), r); err != nil {
		t.Fatalf("after revoke: %v", err)
	}
}

func TestTimeoutAndNoGUINotCountedAsDenial(t *testing.T) {
	r := mustReq(t, secretSpec(writeExe(t, "a")))
	f := &Fake{Block: true}
	g := NewGate(f, config.ApprovalConfig{MaxDenials: 1}, 30*time.Millisecond)
	err := g.Check(context.Background(), r)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err %v", err)
	}
	f.SetErr(ErrNoGUI)
	f.SetBlock(false)
	if err := g.Check(context.Background(), r); !errors.Is(err, ErrNoGUI) {
		t.Fatalf("err %v", err)
	}
	f.SetErr(nil)
	f.SetAnswer(true)
	if err := g.Check(context.Background(), r); err != nil {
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
			errs <- g.Check(context.Background(), r)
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

func TestNoRefsStdioStillAsks(t *testing.T) {
	f := &Fake{Answer: true}
	g := NewGate(f, cfg3, time.Second)
	r := mustReq(t, spec.Server{Command: writeExe(t, "a")})
	if err := g.Check(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	if len(f.AskedList()) != 1 {
		t.Fatal("not asked")
	}
	if err := g.Check(context.Background(), r); err != nil || len(f.AskedList()) != 1 {
		t.Fatalf("not remembered: %v", err)
	}
}

func TestNoRefsStdioDenied(t *testing.T) {
	g := NewGate(&Fake{Answer: false}, cfg3, time.Second)
	r := mustReq(t, spec.Server{Command: writeExe(t, "a")})
	if err := g.Check(context.Background(), r); !errors.Is(err, ErrDenied) {
		t.Fatalf("err %v", err)
	}
}

func TestNoRefsStdioBinaryChangeReasks(t *testing.T) {
	f := &Fake{Answer: true}
	g := NewGate(f, cfg3, time.Second)
	exe := writeExe(t, "a")
	_ = g.Check(context.Background(), mustReq(t, spec.Server{Command: exe}))
	if err := os.WriteFile(exe, []byte("b"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = g.Check(context.Background(), mustReq(t, spec.Server{Command: exe}))
	if n := len(f.AskedList()); n != 2 {
		t.Fatalf("asked %d", n)
	}
}

func TestNoRefsHTTPNoPrompt(t *testing.T) {
	f := &Fake{Answer: false}
	g := NewGate(f, cfg3, time.Second)
	r := mustReq(t, spec.Server{URL: "https://example.com/mcp"})
	if err := g.Check(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	if len(f.AskedList()) != 0 {
		t.Fatal("asked")
	}
}

func TestDialogNoRefs(t *testing.T) {
	txt := mustReq(t, spec.Server{Command: writeExe(t, "a"), Args: []string{"--y"}}).DialogText()
	if !strings.Contains(txt, "\nSecrets   none") {
		t.Fatalf("dialog: %s", txt)
	}
	if !strings.Contains(txt, "\nCommand   ") || !strings.Contains(txt, "\nRuns      ") {
		t.Fatalf("dialog: %s", txt)
	}
	if first := strings.SplitN(txt, "\n", 2)[0]; first != `Allow "srv" to start?` {
		t.Fatalf("headline: %q", first)
	}
}

func TestRevoke(t *testing.T) {
	f := &Fake{Answer: true}
	g := NewGate(f, cfg3, time.Second)
	r := mustReq(t, secretSpec(writeExe(t, "a")))
	_ = g.Check(context.Background(), r)
	g.Revoke(r.Profile, r.Server)
	if len(g.List()) != 0 {
		t.Fatal("still listed")
	}
	_ = g.Check(context.Background(), r)
	if n := len(f.AskedList()); n != 2 {
		t.Fatalf("asked %d", n)
	}
}

func TestUnpinnableFlag(t *testing.T) {
	dir := realTempDir(t)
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
	proj := realTempDir(t)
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
	if h.URL != "http://x/mcp" || len(h.Headers) != 1 || !h.Headers[0].Secret || h.Headers[0].Display != "${keyring:t}" || h.SpecHash == "" {
		t.Fatalf("%+v", h)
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
		Unpinnable: true, URL: "", EnvFrom: []string{"op-env:dev-tools"},
		Env:     []Binding{{"PATH", "/evil", false}, {"MODE", "fast", false}, {"TOKEN", "${keyring:tok}", true}},
		Headers: []Binding{{"Authorization", "Bearer ${keyring:h}", true}},
	}
	txt := r.DialogText()
	first := strings.SplitN(txt, "\n", 2)[0]
	if first != `Allow "srv" to start with secrets?` {
		t.Fatalf("first line %q", first)
	}
	for _, want := range []string{"\nProject   /home/u/proj", "\nProfile   p", "\nCommand   npx", "\nArgs      -y\n          pkg",
		"\nCwd       /home/u/proj", "\nRuns      /usr/bin/npx\n          sha256 abababababab", "\nSecrets   ${keyring:tok}\n          ${op://v/i/f}",
		"MODE=fast", "TOKEN ← ${keyring:tok}", "\nHeaders   Authorization ← Bearer ${keyring:h}",
		"\nenvFrom   ← op-env:dev-tools", "\n⚠ WARNING: npx runs code that keyhole cannot pin.", "\n⚠ WARNING: env PATH can change what code runs"} {
		if !strings.Contains(txt, want) {
			t.Errorf("missing %q in\n%s", want, txt)
		}
	}
	if strings.Contains(txt, strings.Repeat("ab", 20)) {
		t.Error("full hash shown")
	}
	if strings.Contains(txt, "WARNING: env MODE") {
		t.Error("MODE is not dangerous")
	}
	if txt != r.DialogText() {
		t.Error("nondeterministic")
	}
	r.Unpinnable, r.Env = false, nil
	if strings.Contains(r.DialogText(), "WARNING") {
		t.Error("unexpected warning")
	}
	h := Request{ProjectDir: "/p", Server: "s", URL: "https://h/mcp?k=${keyring:k}", Refs: []string{"${keyring:k}"}}
	if ht := h.DialogText(); !strings.Contains(ht, "\nURL       https://h/mcp?k=${keyring:k}") {
		t.Errorf("url missing:\n%s", ht)
	}
}

func TestDialogTextSanitizesAndTruncates(t *testing.T) {
	args := []string{"a\x1b[31m\nFAKE LINE\r\u202e", strings.Repeat("x", 500)}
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
	go func() { done <- g.Check(context.Background(), r) }()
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
	go func() { done <- g.Check(context.Background(), r2) }()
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

func TestDialogTextInvisibleAndSeparators(t *testing.T) {
	bad := []rune{0x2028, 0x2029, 0x3164, 0x115F, 0x1160, 0xFFA0, 0x2800, 0x202E, 0x200B, 0x00A0, 0x0085,
		0x200E, 0x200F, 0x061C, 0x202A, 0x2066, 0x2067, 0x2069}
	for _, c := range bad {
		r := Request{ProjectDir: "/p" + string(c) + "q", Server: "s", Command: "c", Args: []string{"a" + string(c) + "FAKE"},
			Refs: []string{"${keyring:t}"}, Env: []Binding{{"K", "v" + string(c) + "w", false}}}
		txt := r.DialogText()
		if strings.ContainsRune(txt, c) {
			t.Errorf("%U survived", c)
		}
		if !strings.Contains(txt, "aFAKE") {
			t.Errorf("%U: arg mangled\n%s", c, txt)
		}
	}
}

func TestDialogTextHiddenWarning(t *testing.T) {
	r := Request{ProjectDir: "/p", Server: "s", Command: "c", Args: []string{strings.Repeat("x", 300)}, Refs: []string{"${keyring:t}"}}
	if !strings.Contains(r.DialogText(), "WARNING: some arguments or values are hidden") {
		t.Error("no warning for long value")
	}
	r.Args = nil
	for i := 0; i < 25; i++ {
		r.Args = append(r.Args, "a")
	}
	if !strings.Contains(r.DialogText(), "WARNING: some arguments or values are hidden") {
		t.Error("no warning for long list")
	}
	r.Args = []string{"a"}
	if strings.Contains(r.DialogText(), "hidden") {
		t.Error("spurious warning")
	}
}

func TestPairDenialsAcrossSpecVariants(t *testing.T) {
	f := &Fake{Answer: false}
	g := NewGate(f, cfg3, time.Second)
	r := mustReq(t, secretSpec(writeExe(t, "a")))
	for i := 0; i < 3; i++ {
		v := r
		v.SpecHash = "variant" + string(rune('a'+i))
		if err := g.Check(context.Background(), v); !errors.Is(err, ErrDenied) {
			t.Fatalf("%d: %v", i, err)
		}
	}
	v := r
	v.SpecHash = "fresh"
	if err := g.Check(context.Background(), v); !errors.Is(err, ErrAutoDenied) {
		t.Fatalf("variant: %v", err)
	}
	if len(f.AskedList()) != 3 {
		t.Fatal("asked again")
	}
	g.Revoke(r.Profile, r.Server)
	f.SetAnswer(true)
	if err := g.Check(context.Background(), v); err != nil {
		t.Fatal(err)
	}
}

func TestDialogsSerialized(t *testing.T) {
	f := &Fake{Answer: true, Delay: 40 * time.Millisecond}
	g := NewGate(f, cfg3, 5*time.Second)
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := mustReq(t, secretSpec(writeExe(t, "a")))
			r.Server = "s" + string(rune('a'+i))
			if err := g.Check(context.Background(), r); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if len(f.AskedList()) != 4 || f.MaxActive() != 1 {
		t.Fatalf("asked %d, max active %d", len(f.AskedList()), f.MaxActive())
	}
}

func TestWaiterRespectsOwnContext(t *testing.T) {
	f := &Fake{Answer: true, Delay: 300 * time.Millisecond}
	g := NewGate(f, cfg3, 5*time.Second)
	r := mustReq(t, secretSpec(writeExe(t, "a")))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if err := g.Check(ctx, r); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err %v", err)
	}
	// dialog continues; a later check sees the shared outcome
	if err := g.Check(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	if len(f.AskedList()) != 1 {
		t.Fatal("asked twice")
	}
}

type panicApprover struct{}

func (panicApprover) Ask(context.Context, Request) (bool, error) { panic("boom") }

func TestPanickingApproverDoesNotWedge(t *testing.T) {
	g := NewGate(panicApprover{}, cfg3, time.Second)
	r := mustReq(t, secretSpec(writeExe(t, "a")))
	for i := 0; i < 2; i++ {
		done := make(chan error, 1)
		go func() { done <- g.Check(context.Background(), r) }()
		select {
		case err := <-done:
			if err == nil {
				t.Fatal("want error")
			}
		case <-time.After(2 * time.Second):
			t.Fatal("wedged")
		}
	}
}

func TestSymlinkResolvedAndFIFORejected(t *testing.T) {
	dir := realTempDir(t)
	target := filepath.Join(dir, "real")
	_ = os.WriteFile(target, []byte("x"), 0o755)
	link := filepath.Join(dir, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	r, err := NewRequest("p", dir, "s", spec.Server{Command: link})
	if err != nil {
		t.Fatal(err)
	}
	if r.Executable != target || r.ExecLink != link {
		t.Fatalf("%+v", r)
	}
	r.Refs = []string{"${keyring:t}"}
	if !strings.Contains(r.DialogText(), "\nRuns      "+link+"\n          → "+target+"\n") {
		t.Fatalf("%s", r.DialogText())
	}
	fifo := filepath.Join(dir, "fifo")
	if err := syscall.Mkfifo(fifo, 0o755); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := NewRequest("p", dir, "s", spec.Server{Command: fifo}); done <- err }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("fifo accepted")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("fifo hang")
	}
}

func TestUnpinnableNames(t *testing.T) {
	for _, n := range []string{"python3.12", "node22", "ruby3", "perl5", "env", "bunx", "pipx", "docker", "podman", "npx", "bash"} {
		if !isUnpinnable(n) {
			t.Errorf("%s should be unpinnable", n)
		}
	}
	if isUnpinnable("my-server") {
		t.Error("my-server")
	}
	dir := t.TempDir()
	real := filepath.Join(dir, "node")
	_ = os.WriteFile(real, []byte("x"), 0o755)
	link := filepath.Join(dir, "innocent")
	_ = os.Symlink(real, link)
	r, err := NewRequest("p", dir, "s", spec.Server{Command: link})
	if err != nil || !r.Unpinnable {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestQueuedVariantsRecheckDenialLimit(t *testing.T) {
	f := &Fake{Answer: false, Delay: 10 * time.Millisecond}
	g := NewGate(f, cfg3, 5*time.Second)
	base := mustReq(t, secretSpec(writeExe(t, "a")))
	const n = 20
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		go func() {
			v := base
			v.SpecHash = fmt.Sprintf("variant-%d", i)
			errs <- g.Check(context.Background(), v)
		}()
	}
	denied, auto := 0, 0
	for i := 0; i < n; i++ {
		switch err := <-errs; {
		case errors.Is(err, ErrDenied):
			denied++
		case errors.Is(err, ErrAutoDenied):
			auto++
		default:
			t.Fatalf("err %v", err)
		}
	}
	if got := len(f.AskedList()); got != 3 || denied != 3 || auto != n-3 {
		t.Fatalf("asked %d denied %d auto %d", got, denied, auto)
	}
}

func TestQueueTimeNotCountedAgainstTimeout(t *testing.T) {
	f := &Fake{Answer: true, Delay: 60 * time.Millisecond}
	g := NewGate(f, cfg3, 100*time.Millisecond)
	base := mustReq(t, secretSpec(writeExe(t, "a")))
	errs := make(chan error, 4)
	for i := 0; i < 4; i++ {
		go func() {
			v := base
			v.Server = fmt.Sprintf("s%d", i)
			errs <- g.Check(context.Background(), v)
		}()
	}
	for i := 0; i < 4; i++ {
		if err := <-errs; err != nil {
			t.Fatalf("queued request failed: %v", err)
		}
	}
}

func TestDangerousEnvWarningsCapped(t *testing.T) {
	r := Request{ProjectDir: "/p", Server: "s", Refs: []string{"${keyring:t}"}}
	for _, k := range []string{"PATH", "LD_PRELOAD", "NODE_OPTIONS", "PYTHONPATH", "BASH_ENV"} {
		r.Env = append(r.Env, Binding{k, "x", false})
	}
	txt := r.DialogText()
	if n := strings.Count(txt, "can change what code runs"); n != 4 {
		t.Fatalf("%d warning lines:\n%s", n, txt)
	}
	if !strings.Contains(txt, "WARNING: 2 more env vars can change what code runs") {
		t.Fatalf("no summary:\n%s", txt)
	}
}

// A queued request must see the previous denial counted as soon as it gets the
// dialog slot. beforeRecord widens the window between "dialog answered" and
// "outcome recorded"; the slot must stay held across it.
func TestDenialRecordedBeforeSlotReleased(t *testing.T) {
	f := &Fake{Answer: false}
	g := NewGate(f, config.ApprovalConfig{MaxDenials: 1}, 5*time.Second)
	first := make(chan struct{})
	var once sync.Once
	g.beforeRecord = func() {
		once.Do(func() { close(first) })
		time.Sleep(100 * time.Millisecond)
	}
	base := mustReq(t, secretSpec(writeExe(t, "a")))
	errs := make(chan error, 2)
	go func() {
		v := base
		v.SpecHash = "v1"
		errs <- g.Check(context.Background(), v)
	}()
	<-first // v1 has been answered but not yet recorded
	go func() {
		v := base
		v.SpecHash = "v2"
		errs <- g.Check(context.Background(), v)
	}()
	e1, e2 := <-errs, <-errs
	if n := len(f.AskedList()); n != 1 {
		t.Fatalf("asked %d (errs %v, %v)", n, e1, e2)
	}
}

// realTempDir returns t.TempDir() with symlinks resolved: on macOS the temp
// dir lives under /var, a symlink to /private/var, and NewRequest resolves
// executable paths.
func realTempDir(t *testing.T) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return d
}
