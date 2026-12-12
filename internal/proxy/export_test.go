package proxy

import "time"

// SetNow replaces the clock used to expire parked elicitations.
func (e *Endpoint) SetNow(now func() time.Time) { e.now = now }

// SetAfterBegin installs a hook that runs after a call is registered as in
// flight and before it is sent upstream.
func (e *Endpoint) SetAfterBegin(f func()) { e.afterBegin = f }

// Parked returns the number of parked calls.
func (e *Endpoint) Parked() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.parked)
}
