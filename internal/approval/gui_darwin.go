//go:build darwin

package approval

import (
	"context"
	"errors"
	"os/exec"
)

func (GUI) Ask(ctx context.Context, r Request) (bool, error) {
	out, err := exec.CommandContext(ctx, "osascript", osascriptArgs(r.DialogText())...).CombinedOutput()
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if errors.Is(err, exec.ErrNotFound) {
		return false, ErrNoGUI
	}
	return parseOsascript(string(out), err)
}
