package harness

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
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
		if err := os.WriteFile(gi, data, 0o644); err != nil {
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
	git, lerr := exec.LookPath("git")
	if lerr != nil {
		return 0, true, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, git, append([]string{"-C", projectDir}, args...)...)
	for _, kv := range os.Environ() {
		if !isRepoEnv(kv) {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	rerr := cmd.Run()
	if rerr == nil {
		return 0, false, nil
	}
	var ee *exec.ExitError
	if errors.As(rerr, &ee) && ctx.Err() == nil {
		if strings.Contains(stderr.String(), "not a git repository") {
			return 0, true, nil
		}
		if ee.ExitCode() == 1 {
			return 1, false, nil
		}
		return ee.ExitCode(), false, fmt.Errorf("git %s: %w: %s", args[0], rerr, strings.TrimSpace(stderr.String()))
	}
	return 0, false, fmt.Errorf("git %s: %w", args[0], rerr)
}

// gitIgnored asks git whether relPath is ignored; known is false when git
// cannot answer (missing, not a repository).
func gitIgnored(projectDir, relPath string) (ignored, known bool, err error) {
	code, skip, err := runGit(projectDir, "check-ignore", "-q", "--no-index", "--", relPath)
	if err != nil || skip {
		return false, false, err
	}
	return code == 0, true, nil
}

// gitTracked reports whether git tracks relPath; known is false when git
// cannot answer (missing, not a repository).
func gitTracked(projectDir, relPath string) (tracked, known bool, err error) {
	code, skip, err := runGit(projectDir, "ls-files", "--error-unmatch", "--", relPath)
	if err != nil || skip {
		return false, false, err
	}
	return code == 0, true, nil
}

// isRepoEnv reports whether kv is an environment variable that redirects git
// to another repository.
func isRepoEnv(kv string) bool {
	for _, p := range []string{"GIT_DIR=", "GIT_WORK_TREE=", "GIT_INDEX_FILE=", "GIT_COMMON_DIR=", "GIT_PREFIX="} {
		if strings.HasPrefix(kv, p) {
			return true
		}
	}
	return false
}
