//go:build darwin

package approval

import "testing"

// osascript is run by absolute path, never looked up on the daemon's PATH.
func TestOsascriptAbsolutePath(t *testing.T) {
	if osascriptPath != "/usr/bin/osascript" {
		t.Fatalf("osascriptPath = %q", osascriptPath)
	}
}
