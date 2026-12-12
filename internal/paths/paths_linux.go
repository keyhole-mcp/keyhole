//go:build linux

package paths

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

func defaultDirs() (Dirs, error) {
	home, _ := os.UserHomeDir()
	base := func(env, fallback string) (string, error) {
		if v := os.Getenv(env); v != "" {
			return v, nil
		}
		if home == "" {
			return "", fmt.Errorf("cannot resolve home directory for %s fallback", env)
		}
		return filepath.Join(home, fallback), nil
	}
	cfg, err := base("XDG_CONFIG_HOME", ".config")
	if err != nil {
		return Dirs{}, err
	}
	state, err := base("XDG_STATE_HOME", ".local/state")
	if err != nil {
		return Dirs{}, err
	}
	rt := os.Getenv("XDG_RUNTIME_DIR")
	if rt == "" {
		return Dirs{}, errors.New("XDG_RUNTIME_DIR is not set; it is required for the control socket")
	}
	return Dirs{
		Config:  filepath.Join(cfg, "keyhole"),
		State:   filepath.Join(state, "keyhole"),
		Runtime: filepath.Join(rt, "keyhole"),
	}, nil
}
