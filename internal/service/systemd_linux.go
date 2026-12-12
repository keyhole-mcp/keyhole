//go:build linux

package service

import (
	"os"
	"path/filepath"
)

func unitPath() string {
	if x := os.Getenv("XDG_CONFIG_HOME"); x != "" {
		return filepath.Join(x, "systemd", "user", unitName)
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "systemd", "user", unitName)
}

// Render returns the unit path and content for exe. The PATH of the calling
// environment is captured so stdio backends (npx, uvx) are found.
func Render(exe string) (path string, content []byte) {
	return unitPath(), renderSystemd(exe, os.Getenv("PATH"))
}

// Install writes the systemd user unit and enables and starts it.
func Install(exe string, opts Options) error {
	path, content := Render(exe)
	return installSystemd(path, content, opts)
}

// Uninstall disables the unit and removes it.
func Uninstall(opts Options) error { return uninstallSystemd(unitPath(), opts) }

// Status summarizes the unit state.
func Status(opts Options) (string, error) { return statusSystemd(unitPath(), opts) }
