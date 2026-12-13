// Package paths resolves platform-specific keyhole directories.
package paths

import (
	"fmt"
	"os"
	"path/filepath"
)

// Dirs holds the directories keyhole uses.
type Dirs struct {
	Config  string
	State   string
	Runtime string
}

// Default resolves the platform directories without creating them.
func Default() (Dirs, error) { return defaultDirs() }

// ConfigFile is the daemon config file path.
func (d Dirs) ConfigFile() string { return filepath.Join(d.Config, "config.toml") }

// SocketPath is the control socket path.
func (d Dirs) SocketPath() string { return filepath.Join(d.Runtime, "control.sock") }

// ProfilesFile is the profile store path.
func (d Dirs) ProfilesFile() string { return filepath.Join(d.State, "profiles.json") }

// Ensure creates dir (and parents) with mode 0700.
func Ensure(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create %s: %w", dir, err)
	}
	return nil
}
