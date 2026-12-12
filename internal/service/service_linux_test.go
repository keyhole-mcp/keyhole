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
	path, content, err := Render("/opt/keyhole")
	if err != nil {
		t.Fatal(err)
	}
	if path != filepath.Join(cfg, "systemd", "user", "keyhole.service") {
		t.Errorf("path = %q", path)
	}
	if !strings.Contains(string(content), `Environment="PATH=/usr/bin:/home/x/bin"`) {
		t.Errorf("content:\n%s", content)
	}
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", home)
	path, _, err = Render("/opt/keyhole")
	if err != nil {
		t.Fatal(err)
	}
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

func TestRenderSanitizesPath(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("PATH", ".:/usr/bin::bin:~/x")
	_, content, err := Render("/opt/keyhole")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(content), "Environment=\"PATH=/usr/bin\"\n") {
		t.Errorf("content:\n%s", content)
	}
}

func TestRenderNeedsHome(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", "")
	if _, _, err := Render("/opt/keyhole"); err == nil {
		t.Fatal("want error without HOME")
	}
	if err := Install("/opt/keyhole", (&fakeSys{}).opts(nil)); err == nil {
		t.Fatal("Install: want error without HOME")
	}
	if err := Uninstall((&fakeSys{}).opts(nil)); err == nil {
		t.Fatal("Uninstall: want error without HOME")
	}
	if _, err := Status((&fakeSys{}).opts(nil)); err == nil {
		t.Fatal("Status: want error without HOME")
	}
}
