package harness_test

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/keyhole-mcp/keyhole/internal/harness"
)

func TestGetUnknown(t *testing.T) {
	if _, err := harness.Get("nope"); err == nil {
		t.Fatal("want error for unknown harness")
	}
}

func TestForeignEntryMessage(t *testing.T) {
	err := harness.ForeignEntry("gh", "/p/.mcp.json")
	if !errors.Is(err, harness.ErrForeignEntry) {
		t.Fatal("errors.Is failed")
	}
	want := `"gh" exists in /p/.mcp.json and is not managed by keyhole; use --force`
	if err.Error() != want {
		t.Fatalf("got %q", err.Error())
	}
}

func TestForeignReservedEntryMessage(t *testing.T) {
	err := harness.ForeignEntry("keyhole", "/p/.mcp.json")
	if !errors.Is(err, harness.ErrForeignEntry) {
		t.Fatal("errors.Is failed")
	}
	want := `"keyhole" exists in /p/.mcp.json and is not managed by keyhole; keyhole writes its built-in server under that name: remove that entry, or rerun with --force to replace it`
	if err.Error() != want {
		t.Fatalf("got %q", err.Error())
	}
}

func TestValidName(t *testing.T) {
	for _, n := range []string{"a", "gh_1-x"} {
		if !harness.ValidName(n) {
			t.Errorf("%q should be valid", n)
		}
	}
	for _, n := range []string{"", "a.b", "a\"b", "a b", strings.Repeat("a", 65)} {
		if harness.ValidName(n) {
			t.Errorf("%q should be invalid", n)
		}
	}
}

func TestWriteFileAtomic(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "sub", "f")
	if err := harness.WriteFileAtomic(p, []byte("x")); err != nil {
		t.Fatal(err)
	}
	fi, _ := os.Stat(p)
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode())
	}
	di, _ := os.Stat(filepath.Dir(p))
	if di.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode %v", di.Mode())
	}
	ents, _ := os.ReadDir(filepath.Dir(p))
	if len(ents) != 1 {
		t.Fatalf("leftover files: %v", ents)
	}
}

func TestGitignoreAppendOnce(t *testing.T) {
	dir := t.TempDir()
	gi := filepath.Join(dir, ".gitignore")
	if err := os.WriteFile(gi, []byte("node_modules"), 0o644); err != nil {
		t.Fatal(err)
	}
	for i, wantChanged := range []bool{true, false} {
		changed, err := harness.EnsureGitignored(dir, ".mcp.json")
		if err != nil {
			t.Fatal(err)
		}
		if changed != wantChanged {
			t.Fatalf("call %d changed=%v", i, changed)
		}
	}
	b, _ := os.ReadFile(gi)
	if string(b) != "node_modules\n/.mcp.json\n" {
		t.Fatalf("got %q", b)
	}
}

func TestGitignoreExistingForms(t *testing.T) {
	for _, line := range []string{".mcp.json", "/.mcp.json", "  /.mcp.json  "} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("# c\n"+line+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		changed, err := harness.EnsureGitignored(dir, ".mcp.json")
		if err != nil || changed {
			t.Fatalf("%q: changed=%v err=%v", line, changed, err)
		}
	}
	// A comment mentioning the path does not count.
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("# .mcp.json\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if changed, _ := harness.EnsureGitignored(dir, ".mcp.json"); !changed {
		t.Fatal("comment must not match")
	}
}

func TestGitignoreCreates(t *testing.T) {
	dir := t.TempDir()
	if changed, err := harness.EnsureGitignored(dir, ".codex/config.toml"); err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, ".gitignore"))
	if string(b) != "/.codex/config.toml\n" {
		t.Fatalf("got %q", b)
	}
	fi, _ := os.Stat(filepath.Join(dir, ".gitignore"))
	if fi.Mode().Perm() != 0o644 {
		t.Fatalf("mode %v", fi.Mode())
	}
}

func TestTrackedWarning(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...)
		cmd.Env = testGitEnv()
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-q")
	if err := os.WriteFile(filepath.Join(dir, ".mcp.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	run("add", ".mcp.json")
	_, err := harness.EnsureGitignored(dir, ".mcp.json")
	if !errors.Is(err, harness.ErrTracked) {
		t.Fatalf("want ErrTracked, got %v", err)
	}
	if !strings.Contains(err.Error(), "git rm --cached .mcp.json") || !strings.Contains(err.Error(), "token") {
		t.Fatalf("message: %v", err)
	}
}

func TestNotARepoSkipsTrackedCheck(t *testing.T) {
	if _, err := harness.EnsureGitignored(t.TempDir(), ".mcp.json"); err != nil {
		t.Fatal(err)
	}
}

func initRepo(t *testing.T, dir string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", "-C", dir, "init", "-q")
	cmd.Env = testGitEnv()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
}

func TestGitignoreNegationIsNotIgnored(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	initRepo(t, dir)
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("/.mcp.json\n!/.mcp.json\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	changed, err := harness.EnsureGitignored(dir, ".mcp.json")
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, ".gitignore"))
	if string(b) != "/.mcp.json\n!/.mcp.json\n/.mcp.json\n" {
		t.Fatalf("got %q", b)
	}
}

func TestGitFailureIsReported(t *testing.T) {
	bin := t.TempDir()
	script := "#!/bin/sh\necho 'fatal: detected dubious ownership' >&2\nexit 128\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	_, err := harness.EnsureGitignored(t.TempDir(), ".mcp.json")
	if err == nil || errors.Is(err, harness.ErrTracked) {
		t.Fatalf("want non-ErrTracked error, got %v", err)
	}
}

func TestGitMissingSkips(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	if _, err := harness.EnsureGitignored(t.TempDir(), ".mcp.json"); err != nil {
		t.Fatal(err)
	}
}

func TestWriteFileAtomicFollowsSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "real", "t.json")
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.json")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if err := harness.WriteFileAtomic(link, []byte("new")); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Lstat(link); fi.Mode()&os.ModeSymlink == 0 {
		t.Fatal("symlink replaced")
	}
	if b, _ := os.ReadFile(target); string(b) != "new" {
		t.Fatalf("target %q", b)
	}
}

func TestTrackedAndIgnoredDoesNotAppend(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	initRepo(t, dir)
	if err := os.WriteFile(filepath.Join(dir, ".mcp.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("/.mcp.json\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "git", "-C", dir, "add", "-f", ".mcp.json")
	cmd.Env = testGitEnv()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for i := 0; i < 3; i++ {
		changed, err := harness.EnsureGitignored(dir, ".mcp.json")
		if changed || !errors.Is(err, harness.ErrTracked) {
			t.Fatalf("call %d: changed=%v err=%v", i, changed, err)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(dir, ".gitignore")); string(b) != "/.mcp.json\n" {
		t.Fatalf("got %q", b)
	}
}

// testGitEnv is the environment for git calls in tests: no user or system
// config, and none of the GIT_* variables (GIT_DIR, GIT_INDEX_FILE, ...)
// that a git hook running these tests exports for its own repository.
func testGitEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GIT_") {
			env = append(env, kv)
		}
	}
	return append(env, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
}

// TestTrackedWarningIgnoresInheritedRepoEnv checks that the tracked check
// finds the project's own repository whatever GIT_* variables keyhole
// inherits: every variable git itself treats as repository-local
// (git rev-parse --local-env-vars) and the ones that change discovery.
func TestTrackedWarningIgnoresInheritedRepoEnv(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	out, err := exec.CommandContext(t.Context(), "git", "rev-parse", "--local-env-vars").Output()
	if err != nil {
		t.Fatal(err)
	}
	vars := append(strings.Fields(string(out)), "GIT_NAMESPACE", "GIT_CEILING_DIRECTORIES", "GIT_CONFIG_KEY_0", "GIT_CONFIG_VALUE_0")
	root := t.TempDir()
	project := filepath.Join(root, "project")
	if err := os.Mkdir(project, 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", root}, args...)...)
		cmd.Env = testGitEnv()
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-q")
	if err := os.WriteFile(filepath.Join(project, ".mcp.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	run("add", "project/.mcp.json")
	bogus := map[string]string{
		"GIT_CONFIG_COUNT":        "1",
		"GIT_CONFIG_KEY_0":        "core.bogus",
		"GIT_CONFIG_VALUE_0":      "x",
		"GIT_CONFIG_PARAMETERS":   "'unterminated",
		"GIT_IMPLICIT_WORK_TREE":  "0",
		"GIT_NO_REPLACE_OBJECTS":  "1",
		"GIT_REPLACE_REF_BASE":    "refs/bogus/",
		"GIT_NAMESPACE":           "bogus",
		"GIT_CEILING_DIRECTORIES": root,
	}
	for _, v := range vars {
		t.Run(v, func(t *testing.T) {
			val, ok := bogus[v]
			if !ok {
				val = filepath.Join(t.TempDir(), "nonexistent")
			}
			t.Setenv(v, val)
			_, err := harness.EnsureGitignored(project, ".mcp.json")
			if !errors.Is(err, harness.ErrTracked) {
				t.Fatalf("with %s set: want ErrTracked, got %v", v, err)
			}
		})
	}
}

func TestMergeForeignEntry(t *testing.T) {
	const url = "http://127.0.0.1:7317/p/x-1/gh/mcp"
	build := func(e harness.Entry) any { return map[string]any{"url": e.URL} }
	entries := []harness.Entry{{Name: "gh", URL: url}}
	// keyhole's own endpoint, whose name is no longer recorded (a pruned
	// profile, or one from before names were kept per harness).
	own := map[string]any{"gh": map[string]any{"url": url, "headers": map[string]any{"Authorization": "old"}}}
	if _, err := harness.Merge(own, "f", entries, nil, false, build); err != nil {
		t.Fatalf("own entry: %v", err)
	}
	for _, v := range []any{
		map[string]any{"url": "http://127.0.0.1:7317/p/other-1/gh/mcp"},
		map[string]any{"command": "x"},
		map[string]any{},
		"x", nil,
	} {
		if _, err := harness.Merge(map[string]any{"gh": v}, "f", entries, nil, false, build); !errors.Is(err, harness.ErrForeignEntry) {
			t.Errorf("%v: err = %v", v, err)
		}
	}
}
