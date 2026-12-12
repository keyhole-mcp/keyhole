package backend

// Sweep runs one idle sweep immediately.
func (m *Manager) Sweep() { m.sweep() }

// SetAfterSlot installs a hook that runs in Acquire between slot lookup and
// connect.
func (m *Manager) SetAfterSlot(f func()) { m.afterSlot = f }
