//go:build darwin

package approval

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// osacompile compiles AppleScript without running it (no GUI).
func osacompile(t *testing.T, script string) error {
	t.Helper()
	out, err := exec.CommandContext(t.Context(), "/usr/bin/osacompile", "-o", filepath.Join(t.TempDir(), "a.scpt"), "-e", script).CombinedOutput()
	if err != nil {
		t.Logf("osacompile: %s", strings.TrimSpace(string(out)))
	}
	return err
}

// The alert script must compile: a script that does not denies every
// request on macOS (a reserved word as a variable did exactly that).
func TestAlertScriptCompiles(t *testing.T) {
	// The check itself must catch that mistake.
	if osacompile(t, "set app to current application\n") == nil {
		t.Fatal("osacompile accepted a reserved word as a variable; the check proves nothing")
	}
	if err := osacompile(t, alertScript); err != nil {
		t.Fatalf("alert script does not compile: %v", err)
	}
}
