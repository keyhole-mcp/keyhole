//go:build linux

package approval

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"time"
)

// sessionKeys are the variables a dialog needs to reach the desktop session.
var sessionKeys = []string{"DISPLAY", "WAYLAND_DISPLAY", "XAUTHORITY", "XDG_RUNTIME_DIR", "DBUS_SESSION_BUS_ADDRESS"}

// liveEnvTimeout bounds the systemctl call made before each dialog.
const liveEnvTimeout = 2 * time.Second

func (GUI) Ask(ctx context.Context, r Request) (bool, error) {
	return askLinux(ctx, r, os.Environ(), systemdSessionEnv, exec.LookPath)
}

// askLinux shows the dialog with the daemon environment base, overridden by
// the live session values from live. The systemd user service often starts
// before the desktop exports its display variables, so the daemon's own
// environment may be stale or empty; live failing falls back to base.
func askLinux(ctx context.Context, r Request, base []string, live func(context.Context) (map[string]string, error), lookPath func(string) (string, error)) (bool, error) {
	lctx, cancel := context.WithTimeout(ctx, liveEnvTimeout)
	m, err := live(lctx)
	cancel()
	if err != nil {
		m = nil
	}
	env := mergeSessionEnv(base, m)
	tool, path, err := pickLinuxDialog(envLookup(env), lookPath)
	if err != nil {
		return false, err
	}
	msg := r.DialogText()
	if tool == "zenity" {
		return runDialog(ctx, env, path, zenityArgs(msg), 1)
	}
	return runDialog(ctx, env, path, kdialogArgs(msg), 1, 2)
}

// systemdSessionEnv reads the session variables from the systemd user
// manager's current environment.
func systemdSessionEnv(ctx context.Context) (map[string]string, error) {
	out, err := exec.CommandContext(ctx, "systemctl", "--user", "show-environment").Output()
	if err != nil {
		return nil, err
	}
	return parseShowEnvironment(out), nil
}

// parseShowEnvironment extracts sessionKeys from `systemctl --user
// show-environment` output. Lines that are malformed, empty-valued or
// shell-quoted (systemd writes values with special characters as $'...')
// are skipped rather than decoded.
func parseShowEnvironment(out []byte) map[string]string {
	m := map[string]string{}
	for _, l := range strings.Split(string(out), "\n") {
		k, v, ok := strings.Cut(l, "=")
		if !ok || v == "" || !isSessionKey(k) {
			continue
		}
		if strings.HasPrefix(v, "$'") || strings.HasPrefix(v, "'") || strings.HasPrefix(v, `"`) {
			continue
		}
		m[k] = v
	}
	return m
}

func isSessionKey(k string) bool {
	for _, s := range sessionKeys {
		if k == s {
			return true
		}
	}
	return false
}

// mergeSessionEnv returns base with the non-empty values of live replacing
// or adding their keys.
func mergeSessionEnv(base []string, live map[string]string) []string {
	out := make([]string, 0, len(base)+len(live))
	for _, kv := range base {
		k, _, _ := strings.Cut(kv, "=")
		if live[k] != "" {
			continue
		}
		out = append(out, kv)
	}
	for _, k := range sessionKeys {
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

// pickLinuxDialog finds a usable dialog tool or returns ErrNoGUI.
func pickLinuxDialog(getenv func(string) string, lookPath func(string) (string, error)) (string, string, error) {
	if getenv("DISPLAY") == "" && getenv("WAYLAND_DISPLAY") == "" {
		return "", "", ErrNoGUI
	}
	for _, t := range []string{"zenity", "kdialog"} {
		if p, err := lookPath(t); err == nil {
			return t, p, nil
		}
	}
	return "", "", ErrNoGUI
}

// runDialog runs a dialog command with env; exit codes in denyCodes mean
// deny, 0 allow.
func runDialog(ctx context.Context, env []string, name string, args []string, denyCodes ...int) (bool, error) {
	cmd := exec.CommandContext(ctx, name, args...)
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
