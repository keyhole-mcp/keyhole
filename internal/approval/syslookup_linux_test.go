//go:build linux

package approval

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeTool writes an executable shell script dir/name with body.
func writeTool(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// statAs reports every path with the real file type and permissions, but
// owned by uid and with extra mode bits added: a seam for root-owned files.
func statAs(uid uint32, extra fs.FileMode) func(string) (uint32, fs.FileMode, error) {
	return func(p string) (uint32, fs.FileMode, error) {
		fi, err := os.Stat(p)
		if err != nil {
			return 0, 0, err
		}
		return uid, fi.Mode() | extra, nil
	}
}

func TestSysLookupIgnoresPath(t *testing.T) {
	onPath := t.TempDir()
	writeTool(t, onPath, "zenity", "exit 0")
	writeTool(t, onPath, "systemctl", "echo DISPLAY=:99")
	t.Setenv("PATH", onPath+string(os.PathListSeparator)+os.Getenv("PATH"))

	sys := t.TempDir()
	l := sysLookup{dirs: []string{sys}, stat: statAs(0, 0)}
	if p, err := l.find("zenity"); err == nil {
		t.Fatalf("found %s through PATH", p)
	}
	want := writeTool(t, sys, "zenity", "exit 0")
	p, err := l.find("zenity")
	if err != nil || p != want {
		t.Fatalf("find = %q, %v; want %q", p, err, want)
	}

	// The live display lookup must not run a systemctl found on PATH.
	if m, err := systemdSessionEnv(l.find)(context.Background()); err == nil {
		t.Fatalf("ran systemctl from PATH: %v", m)
	}
}

func TestSysLookupOwnership(t *testing.T) {
	cases := []struct {
		name string
		stat func(string) (uint32, fs.FileMode, error)
		ok   bool
	}{
		{"root owned", statAs(0, 0), true},
		{"user owned", statAs(1000, 0), false},
		{"group writable", statAs(0, 0o020), false},
		{"world writable", statAs(0, 0o002), false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Chmod(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			writeTool(t, dir, "kdialog", "exit 0")
			_, err := sysLookup{dirs: []string{dir}, stat: c.stat}.find("kdialog")
			if (err == nil) != c.ok {
				t.Fatalf("err = %v, want ok=%v", err, c.ok)
			}
		})
	}
}

// Only the directory is user owned: the file must still be rejected.
func TestSysLookupChecksDirectory(t *testing.T) {
	dir := t.TempDir()
	tool := writeTool(t, dir, "zenity", "exit 0")
	stat := func(p string) (uint32, fs.FileMode, error) {
		fi, err := os.Stat(p)
		if err != nil {
			return 0, 0, err
		}
		if p == tool {
			return 0, fi.Mode() &^ 0o022, nil
		}
		return 1000, fi.Mode(), nil
	}
	if p, err := (sysLookup{dirs: []string{dir}, stat: stat}).find("zenity"); err == nil {
		t.Fatalf("accepted %s in a user-owned directory", p)
	}
}

// A symlink in a listed directory is judged by its final target.
func TestSysLookupResolvesSymlinks(t *testing.T) {
	sys, user := t.TempDir(), t.TempDir()
	target := writeTool(t, user, "zenity", "exit 0")
	if err := os.Symlink(target, filepath.Join(sys, "zenity")); err != nil {
		t.Fatal(err)
	}
	stat := func(p string) (uint32, fs.FileMode, error) {
		fi, err := os.Stat(p)
		if err != nil {
			return 0, 0, err
		}
		if strings.HasPrefix(p, user) {
			return 1000, fi.Mode(), nil
		}
		return 0, fi.Mode(), nil
	}
	if p, err := (sysLookup{dirs: []string{sys}, stat: stat}).find("zenity"); err == nil {
		t.Fatalf("accepted symlink to user-owned %s", p)
	}
	p, err := sysLookup{dirs: []string{sys}, stat: statAs(0, 0)}.find("zenity")
	if err != nil || p != target {
		t.Fatalf("find = %q, %v; want resolved %q", p, err, target)
	}
}

func TestSysLookupDefaultDirs(t *testing.T) {
	want := []string{"/usr/bin", "/bin", "/usr/local/bin", "/run/current-system/sw/bin"}
	got := defaultSysLookup().dirs
	if strings.Join(got, ":") != strings.Join(want, ":") {
		t.Fatalf("dirs = %v, want %v", got, want)
	}
}

func TestNoDialogErrorNamesDirectories(t *testing.T) {
	l := sysLookup{dirs: []string{"/nonexistent/a", "/nonexistent/b"}, stat: statAs(0, 0)}
	_, _, err := pickLinuxDialog(func(string) string { return ":0" }, l.find, l.dirs)
	if !errors.Is(err, ErrNoGUI) {
		t.Fatalf("err = %v, want ErrNoGUI", err)
	}
	for _, d := range l.dirs {
		if !strings.Contains(err.Error(), d) {
			t.Fatalf("error %q does not name %s", err, d)
		}
	}
}
