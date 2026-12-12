//go:build linux

package approval

import (
	"context"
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
		return runDialog(ctx, path, []string{"--question", "--title=keyhole", "--no-markup", "--no-wrap", "--text=" + msg}, 1)
	}
	return runDialog(ctx, path, []string{"--title", "keyhole", "--yesno", kdialogText(msg)}, 1, 2)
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
