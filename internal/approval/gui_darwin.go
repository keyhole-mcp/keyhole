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

// osascriptCommand builds the dialog command for text.
func osascriptCommand(ctx context.Context, text string) *exec.Cmd {
	return exec.CommandContext(ctx, osascriptPath, osascriptArgs(text)...)
}

// newOsascript is osascriptCommand; tests replace it.
var newOsascript = osascriptCommand

func (GUI) Ask(ctx context.Context, r Request) (bool, error) {
	out, err := newOsascript(ctx, r.DialogText()).CombinedOutput()
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if errors.Is(err, fs.ErrNotExist) {
		return false, ErrNoGUI
	}
	return parseOsascript(string(out), err)
}
