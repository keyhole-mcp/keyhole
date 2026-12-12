//go:build !linux

package daemon

// notify is a no-op outside systemd platforms.
func notify(string) {}
