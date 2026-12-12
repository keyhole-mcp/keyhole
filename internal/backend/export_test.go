package backend

import "time"

// Sweep runs one idle sweep immediately.
func (m *Manager) Sweep() { m.sweep() }

// SetAfterSlot installs a hook that runs in Acquire between slot lookup and
// connect.
func (m *Manager) SetAfterSlot(f func()) { m.afterSlot = f }

// SetCloseTimeout shortens how long Close waits for backends to stop and
// returns a function restoring it.
func SetCloseTimeout(d time.Duration) func() {
	old := closeTimeout
	closeTimeout = d
	return func() { closeTimeout = old }
}
