//go:build linux

package service

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRenderLinuxPaths(t *testing.T) {
	cfg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfg)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", "/usr/bin:/home/x/bin")
	path, content := Render("/opt/keyhole")
	if path != filepath.Join(cfg, "systemd", "user", "keyhole.service") {
		t.Errorf("path = %q", path)
	}
	if !strings.Contains(string(content), `Environment="PATH=/usr/bin:/home/x/bin"`) {
		t.Errorf("content:\n%s", content)
	}
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", home)
	path, _ = Render("/opt/keyhole")
	if path != filepath.Join(home, ".config", "systemd", "user", "keyhole.service") {
		t.Errorf("fallback path = %q", path)
	}
}

func TestInstallLinuxWritesUnitUnderTempHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	f := &fakeSys{outputs: map[string]string{showEnv: "DISPLAY=:0\n"}}
	if err := Install("/opt/keyhole", f.opts(nil)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, ".config/systemd/user/keyhole.service")); err != nil {
		t.Fatal(err)
	}
	if len(f.calls) != 3 {
		t.Errorf("calls = %q", f.calls)
	}
}
