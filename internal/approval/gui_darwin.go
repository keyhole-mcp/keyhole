//go:build darwin

package approval

import (
	"context"
	"errors"
	"io/fs"
	"os/exec"
)

// osascriptPath is run by absolute path: the daemon's PATH usually holds
// user-writable directories (such as /opt/homebrew/bin), where a fake
// osascript would approve every request.
const osascriptPath = "/usr/bin/osascript"

// osascriptCommand builds the alert command for d.
func osascriptCommand(ctx context.Context, d Dialog) *exec.Cmd {
	return exec.CommandContext(ctx, osascriptPath, osascriptArgs(d)...) //nolint:gosec // G204: fixed absolute path; the texts are argv, never script source
}

// newOsascript is osascriptCommand; tests replace it.
var newOsascript = osascriptCommand

func (GUI) Ask(ctx context.Context, r Request) (bool, error) {
	out, err := newOsascript(ctx, r.Dialog()).CombinedOutput()
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if errors.Is(err, fs.ErrNotExist) {
		return false, ErrNoGUI
	}
	return parseOsascript(string(out), err)
}
