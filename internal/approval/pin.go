package approval

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// unpinnable lists launchers and interpreters whose executable hash says
// nothing about the code they run.
var unpinnable = map[string]bool{
	"npx": true, "uvx": true, "uv": true, "node": true, "python": true,
	"python3": true, "sh": true, "bash": true, "zsh": true, "deno": true,
	"bun": true, "pnpm": true, "yarn": true, "npm": true,
}

func isUnpinnable(p string) bool { return unpinnable[filepath.Base(p)] }

// resolveExecutable returns the absolute path of command: bare names go
// through PATH, relative paths with a separator resolve against cwd.
func resolveExecutable(command, cwd string) (string, error) {
	var p string
	if strings.ContainsRune(command, filepath.Separator) {
		p = command
		if !filepath.IsAbs(p) {
			p = filepath.Join(cwd, p)
		}
	} else {
		found, err := exec.LookPath(command)
		if err != nil {
			return "", fmt.Errorf("command %q not found: %w", command, err)
		}
		p = found
	}
	p, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	fi, err := os.Stat(p)
	if err != nil {
		return "", fmt.Errorf("command %q: %w", command, err)
	}
	if !fi.Mode().IsRegular() {
		return "", fmt.Errorf("command %q is not a regular file", command)
	}
	return p, nil
}

func hashFile(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
