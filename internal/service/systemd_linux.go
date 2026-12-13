//go:build linux

package service

import (
	"fmt"
	"os"
	"path/filepath"
)

func unitPath() (string, error) {
	if x := os.Getenv("XDG_CONFIG_HOME"); x != "" {
		return filepath.Join(x, "systemd", "user", unitName), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("locate unit directory: %w", err)
	}
	return filepath.Join(home, ".config", "systemd", "user", unitName), nil
}

// Render returns the unit path and content for exe. The absolute entries of
// the calling environment's PATH are captured so stdio backends (npx, uvx)
// are found.
func Render(exe string) (path string, content []byte, err error) {
	if path, err = unitPath(); err != nil {
		return "", nil, err
	}
	content, err = renderSystemd(exe, sanitizePath(os.Getenv("PATH")))
	return path, content, err
}

// Install writes the systemd user unit, enables and starts it (restarting an
// already installed service).
func Install(exe string, opts Options) error {
	path, content, err := Render(exe)
	if err != nil {
		return err
	}
	return installSystemd(path, content, opts)
}

// Uninstall disables the unit and removes it.
func Uninstall(opts Options) error {
	path, err := unitPath()
	if err != nil {
		return err
	}
	return uninstallSystemd(path, opts)
}

// Status summarizes the unit state.
func Status(opts Options) (string, error) {
	path, err := unitPath()
	if err != nil {
		return "", err
	}
	return statusSystemd(path, opts)
}
