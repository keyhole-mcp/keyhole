package harness

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// ErrTracked is returned (wrapped) when a generated file is already tracked
// by git, so ignoring it has no effect.
var ErrTracked = errors.New("generated file is tracked by git")

// EnsureGitignored makes sure projectDir/.gitignore ignores relPath and
// reports whether it changed the file. If relPath is tracked by git it also
// returns an error matching ErrTracked, so changed may be true together with
// ErrTracked. When git is available and projectDir is a repository, git
// decides whether the path is ignored (so negation rules are honored);
// otherwise a line match on .gitignore is used.
func EnsureGitignored(projectDir, relPath string) (changed bool, err error) {
	gi := filepath.Join(projectDir, ".gitignore")
	data, err := os.ReadFile(gi)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	ignored, known, err := gitIgnored(projectDir, relPath)
	if err != nil {
		return false, err
	}
	if !known {
		for _, line := range strings.Split(string(data), "\n") {
			line = strings.TrimSpace(line)
			if line == relPath || line == "/"+relPath {
				ignored = true
				break
			}
		}
	}
	if !ignored {
		if len(data) > 0 && !bytes.HasSuffix(data, []byte("\n")) {
			data = append(data, '\n')
		}
		data = append(data, "/"+relPath+"\n"...)
		if err := os.WriteFile(gi, data, 0o644); err != nil { //nolint:gosec // G306: a .gitignore is meant to be readable and committed; holds no secrets
			return false, err
		}
		changed = true
	}
	tracked, _, err := gitTracked(projectDir, relPath)
	if err != nil {
		return changed, err
	}
	if tracked {
		return changed, fmt.Errorf("%w: %s contains an endpoint token; run `git rm --cached %s`", ErrTracked, relPath, relPath)
	}
	return changed, nil
}

// runGit runs git in projectDir. skip is true when git is missing or
// projectDir is not a repository; a nonzero exit code is returned as code.
func runGit(projectDir string, args ...string) (code int, skip bool, err error) {
	_, code, skip, err = gitOutput(projectDir, args...)
	return code, skip, err
}

// gitOutput is runGit that also returns git's standard output. skip is
// also true in a directory without a work tree (inside .git, a bare
// repository).
func gitOutput(projectDir string, args ...string) (stdout string, code int, skip bool, err error) {
	git, lerr := exec.LookPath("git")
	if lerr != nil {
		return "", 0, true, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, git, append([]string{"-C", projectDir}, args...)...) //nolint:gosec // G204: git from PATH with keyhole's own arguments, run as argv without a shell
	for _, kv := range os.Environ() {
		if !isRepoEnv(kv) && !isLocaleEnv(kv) && !isPathspecEnv(kv) {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	// English messages, so the "not a repository" checks below hold.
	cmd.Env = append(cmd.Env, "LC_ALL=C")
	var out, stderr bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &stderr
	rerr := cmd.Run()
	if rerr == nil {
		return out.String(), 0, false, nil
	}
	var ee *exec.ExitError
	if errors.As(rerr, &ee) && ctx.Err() == nil {
		msg := stderr.String()
		if strings.Contains(msg, "not a git repository") || strings.Contains(msg, "must be run in a work tree") {
			return "", 0, true, nil
		}
		if ee.ExitCode() == 1 {
			return out.String(), 1, false, nil
		}
		return "", ee.ExitCode(), false, fmt.Errorf("git %s: %w: %s", args[0], rerr, strings.TrimSpace(msg))
	}
	return "", 0, false, fmt.Errorf("git %s: %w", args[0], rerr)
}

// gitIgnored asks git whether relPath is ignored; known is false when git
// cannot answer (missing, not a repository).
func gitIgnored(projectDir, relPath string) (ignored, known bool, err error) {
	// "./" keeps a leading ':' from being read as pathspec magic.
	code, skip, err := runGit(projectDir, "check-ignore", "-q", "--no-index", "--", "./"+relPath)
	if err != nil || skip {
		return false, false, err
	}
	return code == 0, true, nil
}

// gitTracked reports whether git tracks relPath; known is false when git
// cannot answer (missing, not a repository).
func gitTracked(projectDir, relPath string) (tracked, known bool, err error) {
	code, skip, err := runGit(projectDir, "--literal-pathspecs", "ls-files", "--error-unmatch", "--", relPath)
	if err != nil || skip {
		return false, false, err
	}
	return code == 0, true, nil
}

// repoEnv lists the environment variables that tie git to a repository or
// change how it finds one: git's own repository-local list (git rev-parse
// --local-env-vars), plus GIT_NAMESPACE and GIT_CEILING_DIRECTORIES.
var repoEnv = []string{
	"GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_CONFIG", "GIT_CONFIG_PARAMETERS",
	"GIT_CONFIG_COUNT", "GIT_OBJECT_DIRECTORY", "GIT_DIR", "GIT_WORK_TREE",
	"GIT_IMPLICIT_WORK_TREE", "GIT_GRAFT_FILE", "GIT_INDEX_FILE",
	"GIT_NO_REPLACE_OBJECTS", "GIT_REPLACE_REF_BASE", "GIT_PREFIX",
	"GIT_SHALLOW_FILE", "GIT_COMMON_DIR", "GIT_NAMESPACE", "GIT_CEILING_DIRECTORIES",
}

// isRepoEnv reports whether kv is an environment variable that ties git to
// another repository or changes how it finds the project's repository, so
// the tracked check would answer for the wrong one or not at all. The
// GIT_CONFIG_KEY_<n>/GIT_CONFIG_VALUE_<n> pairs go with GIT_CONFIG_COUNT.
func isRepoEnv(kv string) bool {
	name, _, _ := strings.Cut(kv, "=")
	if strings.HasPrefix(name, "GIT_CONFIG_KEY_") || strings.HasPrefix(name, "GIT_CONFIG_VALUE_") {
		return true
	}
	return slices.Contains(repoEnv, name)
}

// isLocaleEnv reports whether kv selects the language of git's messages.
func isLocaleEnv(kv string) bool {
	name, _, _ := strings.Cut(kv, "=")
	return name == "LANGUAGE" || name == "LANG" || strings.HasPrefix(name, "LC_")
}

// isPathspecEnv reports whether kv sets a global pathspec mode
// (GIT_LITERAL_PATHSPECS, GIT_GLOB_PATHSPECS, ...); the tracked check sets
// its own, and git refuses two at once.
func isPathspecEnv(kv string) bool {
	name, _, _ := strings.Cut(kv, "=")
	return strings.HasPrefix(name, "GIT_") && strings.HasSuffix(name, "_PATHSPECS")
}
