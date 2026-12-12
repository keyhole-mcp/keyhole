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
	"syscall"
)

// unpinnable lists launchers and interpreters whose executable hash says
// nothing about the code they run.
var unpinnable = map[string]bool{
	"npx": true, "uvx": true, "uv": true, "python": true, "sh": true, "bash": true,
	"zsh": true, "deno": true, "bun": true, "bunx": true, "pnpm": true, "yarn": true,
	"npm": true, "env": true, "pipx": true, "docker": true, "podman": true,
}

var unpinnablePrefixes = []string{"python", "node", "ruby", "perl"}

func isUnpinnable(name string) bool {
	if unpinnable[name] {
		return true
	}
	for _, p := range unpinnablePrefixes {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// resolveExecutable returns the absolute path of command (bare names go
// through PATH, relative paths with a separator resolve against cwd) and its
// symlink-resolved target.
func resolveExecutable(command, cwd string) (link, target string, err error) {
	p := command
	if strings.ContainsRune(command, filepath.Separator) {
		if !filepath.IsAbs(p) {
			p = filepath.Join(cwd, p)
		}
	} else {
		found, err := exec.LookPath(command)
		if err != nil {
			return "", "", fmt.Errorf("command %q not found: %w", command, err)
		}
		p = found
	}
	link, err = filepath.Abs(p)
	if err != nil {
		return "", "", err
	}
	target, err = filepath.EvalSymlinks(link)
	if err != nil {
		return "", "", fmt.Errorf("command %q: %w", command, err)
	}
	return link, target, nil
}

// hashFile hashes p from one open descriptor that was checked to be a regular
// file. O_NONBLOCK keeps a FIFO from hanging the open.
func hashFile(p string) (string, error) {
	f, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !fi.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a regular file", filepath.Base(p))
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
