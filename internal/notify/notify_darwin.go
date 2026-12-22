//go:build darwin

package notify

import (
	"context"
	"fmt"
	"os/exec"

	"github.com/keyhole-mcp/keyhole/internal/events"
)

// osascriptPath is run by absolute path, like the approval dialog: the
// daemon's PATH may hold user-writable directories.
const osascriptPath = "/usr/bin/osascript"

type osascriptNotifier struct{}

func newPlatform() events.Notifier { return osascriptNotifier{} }

// osascriptNotifyArgs passes the texts as argv; they are never part of the
// script source.
func osascriptNotifyArgs(summary, body string) []string {
	return []string{
		"-e", "on run argv",
		"-e", `display notification (item 2 of argv) with title "keyhole" subtitle (item 1 of argv)`,
		"-e", "end run",
		"--", summary, body,
	}
}

func (osascriptNotifier) Notify(ctx context.Context, summary, body string, _ bool) error {
	if out, err := exec.CommandContext(ctx, osascriptPath, osascriptNotifyArgs(summary, body)...).CombinedOutput(); err != nil { //nolint:gosec // G204: fixed absolute path; the texts are argv, never script source
		return fmt.Errorf("notify: osascript: %w (%d bytes of output)", err, len(out))
	}
	return nil
}
