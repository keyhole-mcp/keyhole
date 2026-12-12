package backend

// Sweep runs one idle sweep immediately.
func (m *Manager) Sweep() { m.sweep() }
