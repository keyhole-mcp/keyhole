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

func needGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
}

// git runs git in dir with the test environment and returns its exit code.
func git(t *testing.T, dir string, args ...string) int {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = testGitEnv()
	out, err := cmd.CombinedOutput()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return 0
}

func mustGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	if code := git(t, dir, args...); code != 0 {
		t.Fatalf("git %v: exit %d", args, code)
	}
}

// realTempRepo returns a new repository's root with symlinks resolved (on
// macOS t.TempDir is under the /var symlink).
func realTempRepo(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	initRepo(t, dir)
	return dir
}

func ignoredByGit(t *testing.T, dir, rel string) bool {
	t.Helper()
	return git(t, dir, "check-ignore", "-q", "--no-index", "--", rel) == 0
}

func TestExcludeAddsToInfoExclude(t *testing.T) {
	needGit(t)
	repo := realTempRepo(t)
	path := filepath.Join(repo, "sub", "new", ".mcp.json") // directory does not exist yet
	for i, wantChanged := range []bool{true, false} {
		r, changed, err := harness.EnsureExcluded(path)
		if err != nil {
			t.Fatalf("call %d: %v", i, err)
		}
		if r.Root != repo || changed != wantChanged {
			t.Fatalf("call %d: root=%q changed=%v", i, r.Root, changed)
		}
		if r.ExcludeFile != filepath.Join(repo, ".git", "info", "exclude") {
			t.Fatalf("exclude file %q", r.ExcludeFile)
		}
	}
	b, err := os.ReadFile(filepath.Join(repo, ".git", "info", "exclude"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(string(b), "\n/sub/new/.mcp.json\n") || strings.Count(string(b), ".mcp.json") != 1 {
		t.Fatalf("exclude = %q", b)
	}
	if _, err := os.Stat(filepath.Join(repo, ".gitignore")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf(".gitignore touched: %v", err)
	}
	if !ignoredByGit(t, repo, "sub/new/.mcp.json") {
		t.Fatal("git does not ignore the file")
	}
}

func TestExcludeCreatesMissingInfoDir(t *testing.T) {
	needGit(t)
	repo := realTempRepo(t)
	if err := os.RemoveAll(filepath.Join(repo, ".git", "info")); err != nil {
		t.Fatal(err)
	}
	if _, changed, err := harness.EnsureExcluded(filepath.Join(repo, "x.json")); err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	if !ignoredByGit(t, repo, "x.json") {
		t.Fatal("git does not ignore the file")
	}
}

func TestExcludeAlreadyIgnoredByGitignore(t *testing.T) {
	needGit(t)
	repo := realTempRepo(t)
	if err := os.WriteFile(filepath.Join(repo, ".gitignore"), []byte("*.json\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, changed, err := harness.EnsureExcluded(filepath.Join(repo, "x.json")); err != nil || changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
}

func TestExcludeEscapesGlobCharacters(t *testing.T) {
	needGit(t)
	repo := realTempRepo(t)
	if _, _, err := harness.EnsureExcluded(filepath.Join(repo, "a[1]*.json")); err != nil {
		t.Fatal(err)
	}
	if !ignoredByGit(t, repo, "a[1]*.json") {
		t.Fatal("the file itself is not ignored")
	}
	if ignoredByGit(t, repo, "a1x.json") {
		t.Fatal("the pattern matches other files")
	}
}

func TestExcludeSymlinkedDirectory(t *testing.T) {
	needGit(t)
	repo := realTempRepo(t)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(repo, link); err != nil {
		t.Fatal(err)
	}
	r, changed, err := harness.EnsureExcluded(filepath.Join(link, "x.json"))
	if err != nil || !changed || r.Root != repo {
		t.Fatalf("root=%q changed=%v err=%v", r.Root, changed, err)
	}
	if !ignoredByGit(t, repo, "x.json") {
		t.Fatal("git does not ignore the file")
	}
}

func TestExcludeLinkedWorktree(t *testing.T) {
	needGit(t)
	repo := realTempRepo(t)
	mustGit(t, repo, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-q", "--allow-empty", "-m", "init")
	wt := filepath.Join(filepath.Dir(repo), filepath.Base(repo)+"-wt")
	t.Cleanup(func() { _ = os.RemoveAll(wt) })
	mustGit(t, repo, "worktree", "add", "-q", wt)
	r, changed, err := harness.EnsureExcluded(filepath.Join(wt, "x.json"))
	if err != nil || !changed || r.Root != wt {
		t.Fatalf("root=%q changed=%v err=%v", r.Root, changed, err)
	}
	if r.ExcludeFile != filepath.Join(repo, ".git", "info", "exclude") {
		t.Fatalf("exclude file %q", r.ExcludeFile)
	}
	if !ignoredByGit(t, wt, "x.json") {
		t.Fatal("git does not ignore the file in the worktree")
	}
}

func TestExcludeTracked(t *testing.T) {
	needGit(t)
	repo := realTempRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "x.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	mustGit(t, repo, "add", "x.json")
	_, _, err := harness.EnsureExcluded(filepath.Join(repo, "x.json"))
	if !errors.Is(err, harness.ErrTracked) {
		t.Fatalf("want ErrTracked, got %v", err)
	}
	if !strings.Contains(err.Error(), "git -C "+repo+" rm --cached x.json") || !strings.Contains(err.Error(), "token") {
		t.Fatalf("message: %v", err)
	}
}

func TestExcludeNotInRepo(t *testing.T) {
	needGit(t)
	r, changed, err := harness.EnsureExcluded(filepath.Join(t.TempDir(), "d", "x.json"))
	if err != nil || changed || r.Root != "" {
		t.Fatalf("root=%q changed=%v err=%v", r.Root, changed, err)
	}
}

func TestExcludeInsideGitDir(t *testing.T) {
	needGit(t)
	repo := realTempRepo(t)
	r, changed, err := harness.EnsureExcluded(filepath.Join(repo, ".git", "x.json"))
	if err != nil || changed || r.Root != "" {
		t.Fatalf("root=%q changed=%v err=%v", r.Root, changed, err)
	}
}

func TestExcludeGitMissing(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	r, changed, err := harness.EnsureExcluded(filepath.Join(t.TempDir(), "x.json"))
	if err != nil || changed || r.Root != "" {
		t.Fatalf("root=%q changed=%v err=%v", r.Root, changed, err)
	}
}

func TestExcludeIgnoresInheritedGitDir(t *testing.T) {
	needGit(t)
	repo := realTempRepo(t)
	other := realTempRepo(t)
	t.Setenv("GIT_DIR", filepath.Join(other, ".git"))
	r, _, err := harness.EnsureExcluded(filepath.Join(repo, "x.json"))
	if err != nil || r.Root != repo {
		t.Fatalf("root=%q err=%v", r.Root, err)
	}
	if b, _ := os.ReadFile(filepath.Join(other, ".git", "info", "exclude")); strings.Contains(string(b), "x.json") {
		t.Fatal("wrote to the inherited repository")
	}
}

func TestExcludeRejectsNewline(t *testing.T) {
	needGit(t)
	repo := realTempRepo(t)
	if _, _, err := harness.EnsureExcluded(filepath.Join(repo, "a\nb")); err == nil {
		t.Fatal("want error for a name git patterns cannot express")
	}
}

// git's messages are localized; recognizing "not a repository" must not
// depend on the user's locale.
func TestExcludeNonEnglishLocale(t *testing.T) {
	needGit(t)
	t.Setenv("LANGUAGE", "de")
	t.Setenv("LC_ALL", "de_DE.UTF-8")
	if r, _, err := harness.EnsureExcluded(filepath.Join(t.TempDir(), "x.json")); err != nil || r.Root != "" {
		t.Fatalf("outside a repo: root=%q err=%v", r.Root, err)
	}
	repo := realTempRepo(t)
	if r, _, err := harness.EnsureExcluded(filepath.Join(repo, ".git", "x.json")); err != nil || r.Root != "" {
		t.Fatalf("inside .git: root=%q err=%v", r.Root, err)
	}
}

// A negation rule in the repository's .gitignore beats info/exclude; that
// is reported instead of claiming the file is ignored.
func TestExcludeOverriddenByNegation(t *testing.T) {
	needGit(t)
	repo := realTempRepo(t)
	if err := os.WriteFile(filepath.Join(repo, ".gitignore"), []byte("!/x.json\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, err := harness.EnsureExcluded(filepath.Join(repo, "x.json"))
	if err == nil || !strings.Contains(err.Error(), "still not ignored") {
		t.Fatalf("err = %v", err)
	}
}

// The tracked check treats the name literally, not as a glob.
func TestExcludeTrackedCheckIsLiteral(t *testing.T) {
	needGit(t)
	repo := realTempRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "a1x.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	mustGit(t, repo, "add", "a1x.json")
	if _, _, err := harness.EnsureExcluded(filepath.Join(repo, "a[1]*.json")); err != nil {
		t.Fatalf("err = %v", err)
	}
}

// A pathspec mode exported by the user's shell conflicts with the literal
// tracked check; keyhole drops it.
func TestPathspecEnvIsDropped(t *testing.T) {
	needGit(t)
	for _, v := range []string{"GIT_ICASE_PATHSPECS", "GIT_GLOB_PATHSPECS", "GIT_NOGLOB_PATHSPECS", "GIT_LITERAL_PATHSPECS"} {
		t.Run(v, func(t *testing.T) {
			t.Setenv(v, "1")
			repo := realTempRepo(t)
			if _, err := harness.EnsureGitignored(repo, ".mcp.json"); err != nil {
				t.Fatalf("EnsureGitignored: %v", err)
			}
			if _, _, err := harness.EnsureExcluded(filepath.Join(repo, "x.json")); err != nil {
				t.Fatalf("EnsureExcluded: %v", err)
			}
		})
	}
}

// A name starting with ':' is a file name, not pathspec magic.
func TestExcludeColonName(t *testing.T) {
	needGit(t)
	repo := realTempRepo(t)
	for i := 0; i < 2; i++ {
		if _, _, err := harness.EnsureExcluded(filepath.Join(repo, ":x.json")); err != nil {
			t.Fatalf("call %d: %v", i, err)
		}
	}
	b, _ := os.ReadFile(filepath.Join(repo, ".git", "info", "exclude"))
	if strings.Count(string(b), "/:x.json\n") != 1 {
		t.Fatalf("exclude = %q", b)
	}
}

// When a negation keeps winning, reruns warn again but add no duplicates.
func TestExcludeNegationNoDuplicates(t *testing.T) {
	needGit(t)
	repo := realTempRepo(t)
	if err := os.WriteFile(filepath.Join(repo, ".gitignore"), []byte("!/x.json\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, _, err := harness.EnsureExcluded(filepath.Join(repo, "x.json")); err == nil {
			t.Fatalf("call %d: want error", i)
		}
	}
	b, _ := os.ReadFile(filepath.Join(repo, ".git", "info", "exclude"))
	if strings.Count(string(b), "/x.json\n") != 1 {
		t.Fatalf("exclude = %q", b)
	}
}
