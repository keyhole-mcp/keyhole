package harness

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// ErrTracked is returned (wrapped) when a generated file is already tracked
// by git, so ignoring it has no effect.
var ErrTracked = errors.New("generated file is tracked by git")

// EnsureGitignored makes sure projectDir/.gitignore ignores relPath and
// reports whether it changed the file. If relPath is tracked by git it also
// returns an error matching ErrTracked.
func EnsureGitignored(projectDir, relPath string) (changed bool, err error) {
	gi := filepath.Join(projectDir, ".gitignore")
	data, err := os.ReadFile(gi)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	found := false
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == relPath || line == "/"+relPath {
			found = true
			break
		}
	}
	if !found {
		if len(data) > 0 && !bytes.HasSuffix(data, []byte("\n")) {
			data = append(data, '\n')
		}
		data = append(data, "/"+relPath+"\n"...)
		if err := os.WriteFile(gi, data, 0o644); err != nil {
			return false, err
		}
		changed = true
	}
	if isTracked(projectDir, relPath) {
		return changed, fmt.Errorf("%w: %s contains an endpoint token; run `git rm --cached %s`", ErrTracked, relPath, relPath)
	}
	return changed, nil
}

// isTracked reports whether git tracks relPath. A missing git or a non-repo
// directory counts as not tracked.
func isTracked(projectDir, relPath string) bool {
	git, err := exec.LookPath("git")
	if err != nil {
		return false
	}
	return exec.Command(git, "-C", projectDir, "ls-files", "--error-unmatch", "--", relPath).Run() == nil
}
