//go:build darwin

package service

import (
	"os"
	"path/filepath"
)

func plistPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "LaunchAgents", launchLabel+".plist")
}

func logPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "Logs", "keyhole.log")
}

// Render returns the plist path and content for exe. The PATH of the calling
// environment is captured so stdio backends (npx, uvx) are found.
func Render(exe string) (path string, content []byte) {
	return plistPath(), renderPlist(exe, os.Getenv("PATH"), logPath())
}

// Install writes the LaunchAgent and loads or restarts it.
func Install(exe string, opts Options) error {
	if err := os.MkdirAll(filepath.Dir(logPath()), 0o755); err != nil {
		return err
	}
	path, content := Render(exe)
	return installLaunchd(os.Getuid(), path, content, opts)
}

// Uninstall unloads the agent and removes the plist.
func Uninstall(opts Options) error { return uninstallLaunchd(os.Getuid(), plistPath(), opts) }

// Status summarizes the agent state.
func Status(opts Options) (string, error) { return statusLaunchd(os.Getuid(), plistPath(), opts) }
