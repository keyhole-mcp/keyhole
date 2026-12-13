//go:build linux

package paths

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLinuxPathsXDG(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "/x/cfg")
	t.Setenv("XDG_STATE_HOME", "/x/state")
	t.Setenv("XDG_RUNTIME_DIR", "/x/run")
	d, err := Default()
	if err != nil {
		t.Fatal(err)
	}
	if got, want := d.SocketPath(), "/x/run/keyhole/control.sock"; got != want {
		t.Errorf("socket %q want %q", got, want)
	}
	if got, want := d.ConfigFile(), "/x/cfg/keyhole/config.toml"; got != want {
		t.Errorf("config %q want %q", got, want)
	}
	if got, want := d.ProfilesFile(), "/x/state/keyhole/profiles.json"; got != want {
		t.Errorf("profiles %q want %q", got, want)
	}
}

func TestLinuxFallbacks(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("XDG_RUNTIME_DIR", "/x/run")
	t.Setenv("HOME", "/h")
	d, err := Default()
	if err != nil {
		t.Fatal(err)
	}
	if d.Config != "/h/.config/keyhole" || d.State != "/h/.local/state/keyhole" {
		t.Errorf("unexpected %+v", d)
	}
}

func TestLinuxRuntimeDirMissing(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", "")
	_, err := Default()
	if err == nil || !strings.Contains(err.Error(), "XDG_RUNTIME_DIR") {
		t.Fatalf("want XDG_RUNTIME_DIR error, got %v", err)
	}
}

func TestEnsureMode(t *testing.T) {
	parent := filepath.Join(t.TempDir(), "a")
	dir := filepath.Join(parent, "b")
	if err := Ensure(dir); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{parent, dir} {
		fi, err := os.Stat(d)
		if err != nil {
			t.Fatal(err)
		}
		if got := fi.Mode().Perm(); got != 0o700 {
			t.Errorf("%s mode %o want 700", d, got)
		}
	}
}
