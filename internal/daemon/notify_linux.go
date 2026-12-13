//go:build linux

package daemon

import sddaemon "github.com/coreos/go-systemd/v22/daemon"

// notify sends a systemd readiness/state message; a no-op without NOTIFY_SOCKET.
func notify(state string) { _, _ = sddaemon.SdNotify(false, state) }
