//go:build darwin

package service

import (
	"fmt"
	"os"
	"path/filepath"
)

func plistPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("locate home directory: %w", err)
	}
	return filepath.Join(home, "Library", "LaunchAgents", launchLabel+".plist"), nil
}

func logPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("locate home directory: %w", err)
	}
	return filepath.Join(home, "Library", "Logs", "keyhole.log"), nil
}

// Render returns the plist path and content for exe. The absolute entries of
// the calling environment's PATH are captured so stdio backends (npx, uvx)
// are found.
func Render(exe string) (path string, content []byte, err error) {
	if path, err = plistPath(); err != nil {
		return "", nil, err
	}
	log, err := logPath()
	if err != nil {
		return "", nil, err
	}
	content, err = renderPlist(exe, sanitizePath(os.Getenv("PATH")), log)
	return path, content, err
}

// Install writes the LaunchAgent and loads or restarts it.
func Install(exe string, opts Options) error {
	path, content, err := Render(exe)
	if err != nil {
		return err
	}
	log, _ := logPath()
	if err := os.MkdirAll(filepath.Dir(log), 0o755); err != nil { //nolint:gosec // G301: ~/Library/Logs, a standard user directory
		return err
	}
	return installLaunchd(os.Getuid(), path, content, opts)
}

// Uninstall unloads the agent and removes the plist.
func Uninstall(opts Options) error {
	path, err := plistPath()
	if err != nil {
		return err
	}
	return uninstallLaunchd(os.Getuid(), path, opts)
}

// Status summarizes the agent state.
func Status(opts Options) (string, error) {
	path, err := plistPath()
	if err != nil {
		return "", err
	}
	return statusLaunchd(os.Getuid(), path, opts)
}
