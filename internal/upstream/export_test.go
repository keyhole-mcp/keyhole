package upstream

import "time"

// SetTerminateDuration shortens the stdio shutdown grace period for tests and
// returns a function restoring it.
func SetTerminateDuration(d time.Duration) func() {
	old := terminateDuration
	terminateDuration = d
	return func() { terminateDuration = old }
}
