// Package notify shows desktop notifications for security events: over the
// freedesktop notification D-Bus interface on Linux and with
// /usr/bin/osascript on macOS. Other platforms return errors.ErrUnsupported.
package notify

import "github.com/keyhole-mcp/keyhole/internal/events"

// New returns the notifier for this platform.
func New() events.Notifier { return newPlatform() }
