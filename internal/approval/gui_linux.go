//go:build linux

package approval

import (
	"context"
	"errors"
	"os"
	"os/exec"
)

func (GUI) Ask(ctx context.Context, r Request) (bool, error) {
	tool, path, err := pickLinuxDialog(os.Getenv, exec.LookPath)
	if err != nil {
		return false, err
	}
	msg := r.DialogText()
	if tool == "zenity" {
		return runDialog(ctx, path, zenityArgs(msg), 1)
	}
	return runDialog(ctx, path, kdialogArgs(msg), 1, 2)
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

// runDialog runs a dialog command; exit codes in denyCodes mean deny, 0 allow.
func runDialog(ctx context.Context, name string, args []string, denyCodes ...int) (bool, error) {
	err := exec.CommandContext(ctx, name, args...).Run()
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
