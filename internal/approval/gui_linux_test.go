//go:build linux

package approval

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestPickLinuxDialog(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	has := func(names ...string) func(string) (string, error) {
		return func(n string) (string, error) {
			for _, x := range names {
				if x == n {
					return "/bin/" + n, nil
				}
			}
			return "", errors.New("nf")
		}
	}
	if _, _, err := pickLinuxDialog(env(nil), has("zenity"), nil); !errors.Is(err, ErrNoGUI) {
		t.Fatal("no display should be ErrNoGUI")
	}
	if _, _, err := pickLinuxDialog(env(map[string]string{"DISPLAY": ":0"}), has(), nil); !errors.Is(err, ErrNoGUI) {
		t.Fatal("no tool should be ErrNoGUI")
	}
	n, _, err := pickLinuxDialog(env(map[string]string{"WAYLAND_DISPLAY": "w"}), has("kdialog", "zenity"), nil)
	if err != nil || n != "zenity" {
		t.Fatal(n, err)
	}
	n, _, err = pickLinuxDialog(env(map[string]string{"DISPLAY": ":0"}), has("kdialog"), nil)
	if err != nil || n != "kdialog" {
		t.Fatal(n, err)
	}
}

func TestPickLinuxDialogPrefersKdialogOnKDE(t *testing.T) {
	has := func(names ...string) func(string) (string, error) {
		return func(n string) (string, error) {
			for _, x := range names {
				if x == n {
					return "/usr/bin/" + n, nil
				}
			}
			return "", errors.New("nf")
		}
	}
	for _, tc := range []struct {
		desktop string
		tools   []string
		want    string
	}{
		{"KDE", []string{"zenity", "kdialog"}, "kdialog"},
		{"kde", []string{"zenity", "kdialog"}, "kdialog"},
		{"ubuntu:KDE", []string{"zenity", "kdialog"}, "kdialog"},
		{"KDE", []string{"zenity"}, "zenity"},
		{"GNOME", []string{"zenity", "kdialog"}, "zenity"},
		{"KDEish", []string{"zenity", "kdialog"}, "zenity"},
		{"", []string{"zenity", "kdialog"}, "zenity"},
	} {
		env := map[string]string{"DISPLAY": ":0", "XDG_CURRENT_DESKTOP": tc.desktop}
		n, p, err := pickLinuxDialog(func(k string) string { return env[k] }, has(tc.tools...), nil)
		if err != nil || n != tc.want || p != "/usr/bin/"+tc.want {
			t.Errorf("desktop %q tools %v: got %q %q %v, want %q", tc.desktop, tc.tools, n, p, err, tc.want)
		}
	}
}

func TestParseShowEnvironment(t *testing.T) {
	out := "DISPLAY=:1\n" +
		"WAYLAND_DISPLAY=wayland-1\n" +
		"XDG_CURRENT_DESKTOP=KDE\n" +
		"XAUTHORITY=$'/tmp/x\\nauth'\n" + // shell-escaped: skipped
		"garbage line\n" +
		"=novalue\n" +
		"HOME=/home/u\n" + // not a session key
		"XDG_RUNTIME_DIR=/run/user/1000\n" +
		"DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus\n"
	got := parseShowEnvironment([]byte(out))
	// XDG_RUNTIME_DIR and DBUS_SESSION_BUS_ADDRESS are never taken from the
	// user manager: the daemon's own values are right for its session.
	want := map[string]string{
		"DISPLAY":             ":1",
		"WAYLAND_DISPLAY":     "wayland-1",
		"XDG_CURRENT_DESKTOP": "KDE",
	}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
}

func TestMergeSessionEnv(t *testing.T) {
	base := []string{"PATH=/bin", "DISPLAY=:0", "XAUTHORITY=/old"}
	got := mergeSessionEnv(base, map[string]string{"DISPLAY": ":1", "WAYLAND_DISPLAY": "w"})
	m := envMap(got)
	if m["PATH"] != "/bin" || m["DISPLAY"] != ":1" || m["WAYLAND_DISPLAY"] != "w" || m["XAUTHORITY"] != "/old" {
		t.Fatalf("merged = %v", got)
	}
	if n := countKey(got, "DISPLAY"); n != 1 {
		t.Fatalf("DISPLAY appears %d times", n)
	}
}

func TestMergeSessionEnvIgnoresRuntimeAndBus(t *testing.T) {
	base := []string{"XDG_RUNTIME_DIR=/run/user/1000", "DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus"}
	got := envMap(mergeSessionEnv(base, map[string]string{
		"XDG_RUNTIME_DIR":          "/tmp/evil",
		"DBUS_SESSION_BUS_ADDRESS": "unix:path=/tmp/evil/bus",
	}))
	if got["XDG_RUNTIME_DIR"] != "/run/user/1000" || got["DBUS_SESSION_BUS_ADDRESS"] != "unix:path=/run/user/1000/bus" {
		t.Fatalf("merged = %v", pick(got))
	}
}

func envMap(env []string) map[string]string {
	m := map[string]string{}
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok {
			m[k] = v
		}
	}
	return m
}

// pick keeps only the session keys so failures never print the whole env.
func pick(m map[string]string) map[string]string {
	out := map[string]string{}
	for _, k := range []string{"DISPLAY", "WAYLAND_DISPLAY", "XAUTHORITY", "XDG_RUNTIME_DIR", "DBUS_SESSION_BUS_ADDRESS", "KEEP"} {
		if v, ok := m[k]; ok {
			out[k] = v
		}
	}
	return out
}

func countKey(env []string, key string) int {
	n := 0
	for _, kv := range env {
		if strings.HasPrefix(kv, key+"=") {
			n++
		}
	}
	return n
}

// fakeDialog writes an executable named zenity that records its environment
// to a file and exits with code. It returns a lookPath finding it.
func fakeDialog(t *testing.T, code int) (func(string) (string, error), string) {
	t.Helper()
	dir := t.TempDir()
	rec := filepath.Join(dir, "env.out")
	script := filepath.Join(dir, "zenity")
	body := "#!/bin/sh\nenv > '" + rec + "'\nexit " + strconv.Itoa(code) + "\n"
	if err := os.WriteFile(script, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	return func(n string) (string, error) {
		if n == "zenity" {
			return script, nil
		}
		return "", errors.New("nf")
	}, rec
}

func readRecordedEnv(t *testing.T, rec string) map[string]string {
	t.Helper()
	b, err := os.ReadFile(rec)
	if err != nil {
		t.Fatalf("dialog did not run: %v", err)
	}
	return envMap(strings.Split(strings.TrimSpace(string(b)), "\n"))
}

func liveEnv(m map[string]string, err error) func(context.Context) (map[string]string, error) {
	return func(context.Context) (map[string]string, error) { return m, err }
}

func TestAskLinuxLiveEnvironment(t *testing.T) {
	req := Request{}

	t.Run("live wayland with empty daemon env", func(t *testing.T) {
		look, rec := fakeDialog(t, 0)
		ok, err := askLinux(context.Background(), req, []string{"PATH=/bin:/usr/bin"},
			liveEnv(map[string]string{"WAYLAND_DISPLAY": "wayland-1"}, nil), look, nil)
		if err != nil || !ok {
			t.Fatal(ok, err)
		}
		got := readRecordedEnv(t, rec)
		if got["WAYLAND_DISPLAY"] != "wayland-1" {
			t.Fatalf("dialog env = %v", pick(got))
		}
	})

	t.Run("live overrides stale daemon values", func(t *testing.T) {
		look, rec := fakeDialog(t, 0)
		base := []string{"PATH=/bin:/usr/bin", "DISPLAY=:0", "XAUTHORITY=/stale", "KEEP=1"}
		if _, err := askLinux(context.Background(), req, base,
			liveEnv(map[string]string{"DISPLAY": ":5", "XAUTHORITY": "/fresh"}, nil), look, nil); err != nil {
			t.Fatal(err)
		}
		got := readRecordedEnv(t, rec)
		if got["DISPLAY"] != ":5" || got["XAUTHORITY"] != "/fresh" || got["KEEP"] != "1" {
			t.Fatalf("dialog env = %v", pick(got))
		}
	})

	t.Run("runtime dir and bus come from the daemon env", func(t *testing.T) {
		look, rec := fakeDialog(t, 0)
		base := []string{"PATH=/bin:/usr/bin", "XDG_RUNTIME_DIR=/run/user/1000", "DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus"}
		if _, err := askLinux(context.Background(), req, base,
			liveEnv(map[string]string{
				"WAYLAND_DISPLAY":          "/run/user/1000/wayland-1", // absolute: allowed by the protocol
				"XDG_RUNTIME_DIR":          "/tmp/evil",
				"DBUS_SESSION_BUS_ADDRESS": "unix:path=/tmp/evil/bus",
			}, nil), look, nil); err != nil {
			t.Fatal(err)
		}
		got := readRecordedEnv(t, rec)
		if got["WAYLAND_DISPLAY"] != "/run/user/1000/wayland-1" || got["XDG_RUNTIME_DIR"] != "/run/user/1000" ||
			got["DBUS_SESSION_BUS_ADDRESS"] != "unix:path=/run/user/1000/bus" {
			t.Fatalf("dialog env = %v", pick(got))
		}
	})

	t.Run("systemctl failure falls back to daemon env", func(t *testing.T) {
		look, rec := fakeDialog(t, 1)
		ok, err := askLinux(context.Background(), req, []string{"PATH=/bin:/usr/bin", "DISPLAY=:0"},
			liveEnv(nil, errors.New("systemctl: not found")), look, nil)
		if err != nil || ok {
			t.Fatal("exit 1 should be a deny", ok, err)
		}
		if got := readRecordedEnv(t, rec); got["DISPLAY"] != ":0" {
			t.Fatalf("dialog env = %v", pick(got))
		}
	})

	t.Run("neither has a display", func(t *testing.T) {
		look, rec := fakeDialog(t, 0)
		_, err := askLinux(context.Background(), req, []string{"PATH=/bin"},
			liveEnv(map[string]string{"XDG_RUNTIME_DIR": "/run/user/1"}, nil), look, nil)
		if !errors.Is(err, ErrNoGUI) {
			t.Fatalf("err = %v, want ErrNoGUI", err)
		}
		if _, err := os.Stat(rec); err == nil {
			t.Fatal("dialog ran without a display")
		}
	})

	t.Run("live empty value does not hide daemon value", func(t *testing.T) {
		look, rec := fakeDialog(t, 0)
		if _, err := askLinux(context.Background(), req, []string{"PATH=/bin", "DISPLAY=:0"},
			liveEnv(map[string]string{}, nil), look, nil); err != nil {
			t.Fatal(err)
		}
		if got := readRecordedEnv(t, rec); got["DISPLAY"] != ":0" {
			t.Fatalf("dialog env = %v", pick(got))
		}
	})

	t.Run("live lookup is bounded", func(t *testing.T) {
		look, _ := fakeDialog(t, 0)
		live := func(ctx context.Context) (map[string]string, error) {
			d, ok := ctx.Deadline()
			if !ok || time.Until(d) > liveEnvTimeout {
				t.Errorf("live lookup ctx has no deadline within %s", liveEnvTimeout)
			}
			return map[string]string{"DISPLAY": ":1"}, nil
		}
		if _, err := askLinux(context.Background(), req, []string{"PATH=/bin"}, live, look, nil); err != nil {
			t.Fatal(err)
		}
	})
}
