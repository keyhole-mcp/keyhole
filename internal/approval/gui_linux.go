//go:build linux

package approval

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// liveKeys are the display variables taken from the systemd user manager's
// live environment. XDG_CURRENT_DESKTOP only picks which root-owned dialog
// tool is shown (see pickLinuxDialog). XDG_RUNTIME_DIR and DBUS_SESSION_BUS_ADDRESS always come
// from the daemon's own environment: they are correct for its session, and
// taking them from the user manager would let anyone who can change that
// environment redirect the dialog's runtime directory and bus.
var liveKeys = []string{"DISPLAY", "WAYLAND_DISPLAY", "XAUTHORITY", "XDG_CURRENT_DESKTOP"}

// liveEnvTimeout bounds the systemctl call made before each dialog.
const liveEnvTimeout = 2 * time.Second

func (GUI) Ask(ctx context.Context, r Request) (bool, error) {
	l := defaultSysLookup()
	return askLinux(ctx, r, os.Environ(), systemdSessionEnv(l.find), l.find, l.dirs)
}

// askLinux shows the dialog found by lookPath (which searches dirs) with the daemon environment base, overridden by
// the live display values from live (liveKeys only). The systemd user service often starts
// before the desktop exports its display variables, so the daemon's own
// environment may be stale or empty; live failing falls back to base.
func askLinux(ctx context.Context, r Request, base []string, live func(context.Context) (map[string]string, error), lookPath func(string) (string, error), dirs []string) (bool, error) {
	lctx, cancel := context.WithTimeout(ctx, liveEnvTimeout)
	m, err := live(lctx)
	cancel()
	if err != nil {
		m = nil
	}
	env := mergeSessionEnv(base, m)
	tool, path, err := pickLinuxDialog(envLookup(env), lookPath, dirs)
	if err != nil {
		return false, err
	}
	d := r.Dialog()
	if tool == "zenity" {
		return runDialog(ctx, env, path, zenityArgs(d), 1)
	}
	return runDialog(ctx, env, path, kdialogArgs(d), 1, 2)
}

// systemdSessionEnv reads the display variables from the systemd user
// manager's current environment, running the systemctl that find returns.
func systemdSessionEnv(find func(string) (string, error)) func(context.Context) (map[string]string, error) {
	return func(ctx context.Context) (map[string]string, error) {
		systemctl, err := find("systemctl")
		if err != nil {
			return nil, err
		}
		out, err := exec.CommandContext(ctx, systemctl, "--user", "show-environment").Output() //nolint:gosec // G204: systemctl from find, which searches root-owned system directories (defaultSysLookup)
		if err != nil {
			return nil, err
		}
		return parseShowEnvironment(out), nil
	}
}

// parseShowEnvironment extracts liveKeys from `systemctl --user
// show-environment` output. Lines that are malformed, empty-valued or
// shell-quoted (systemd writes values with special characters as $'...')
// are skipped rather than decoded.
func parseShowEnvironment(out []byte) map[string]string {
	m := map[string]string{}
	for _, l := range strings.Split(string(out), "\n") {
		k, v, ok := strings.Cut(l, "=")
		if !ok || v == "" || !isLiveKey(k) {
			continue
		}
		if strings.HasPrefix(v, "$'") || strings.HasPrefix(v, "'") || strings.HasPrefix(v, `"`) {
			continue
		}
		m[k] = v
	}
	return m
}

func isLiveKey(k string) bool {
	for _, s := range liveKeys {
		if k == s {
			return true
		}
	}
	return false
}

// mergeSessionEnv returns base with the non-empty liveKeys values of live
// replacing or adding their keys; other keys in live are ignored.
func mergeSessionEnv(base []string, live map[string]string) []string {
	out := make([]string, 0, len(base)+len(liveKeys))
	for _, kv := range base {
		k, _, _ := strings.Cut(kv, "=")
		if isLiveKey(k) && live[k] != "" {
			continue
		}
		out = append(out, kv)
	}
	for _, k := range liveKeys {
		if v := live[k]; v != "" {
			out = append(out, k+"="+v)
		}
	}
	return out
}

// envLookup is getenv over env; the last entry for a key wins, as in exec.
func envLookup(env []string) func(string) string {
	return func(key string) string {
		v := ""
		for _, kv := range env {
			if k, val, ok := strings.Cut(kv, "="); ok && k == key {
				v = val
			}
		}
		return v
	}
}

// pickLinuxDialog finds a usable dialog tool with lookPath or returns
// ErrNoGUI; dirs are the directories lookPath searches, named in the error.
// zenity comes first, except on KDE, where kdialog matches the desktop.
func pickLinuxDialog(getenv func(string) string, lookPath func(string) (string, error), dirs []string) (string, string, error) {
	if getenv("DISPLAY") == "" && getenv("WAYLAND_DISPLAY") == "" {
		return "", "", ErrNoGUI
	}
	order := []string{"zenity", "kdialog"}
	if isKDE(getenv("XDG_CURRENT_DESKTOP")) {
		order = []string{"kdialog", "zenity"}
	}
	for _, t := range order {
		if p, err := lookPath(t); err == nil {
			return t, p, nil
		}
	}
	return "", "", fmt.Errorf("%w: no root-owned zenity or kdialog in %s", ErrNoGUI, strings.Join(dirs, ", "))
}

// isKDE reports whether the colon-separated XDG_CURRENT_DESKTOP list names
// KDE.
func isKDE(desktops string) bool {
	for _, d := range strings.Split(desktops, ":") {
		if strings.EqualFold(d, "KDE") {
			return true
		}
	}
	return false
}

// runDialog runs a dialog command with env; exit codes in denyCodes mean
// deny, 0 allow.
func runDialog(ctx context.Context, env []string, name string, args []string, denyCodes ...int) (bool, error) {
	cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // G204: name comes from pickLinuxDialog's root-owned directories; args are argv, never shell
	cmd.Env = env
	err := cmd.Run()
	if err == nil {
		return true, nil
	}
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		for _, c := range denyCodes {
			if ee.ExitCode() == c {
				return false, nil
			}
		}
	}
	return false, err
}
