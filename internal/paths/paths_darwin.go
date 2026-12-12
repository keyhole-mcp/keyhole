//go:build darwin

package paths

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

func defaultDirs() (Dirs, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Dirs{}, fmt.Errorf("cannot resolve home directory: %w", err)
	}
	if home == "" {
		return Dirs{}, errors.New("cannot resolve home directory: HOME is empty")
	}
	d := filepath.Join(home, "Library", "Application Support", "keyhole")
	return Dirs{Config: d, State: d, Runtime: d}, nil
}
