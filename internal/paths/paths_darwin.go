//go:build darwin

package paths

import (
	"fmt"
	"os"
	"path/filepath"
)

func defaultDirs() (Dirs, error) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return Dirs{}, fmt.Errorf("cannot resolve home directory: %v", err)
	}
	d := filepath.Join(home, "Library", "Application Support", "keyhole")
	return Dirs{Config: d, State: d, Runtime: d}, nil
}
