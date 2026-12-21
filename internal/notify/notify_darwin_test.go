//go:build darwin

package notify

import (
	"slices"
	"testing"
)

func TestOsascriptNotifyArgs(t *testing.T) {
	got := osascriptNotifyArgs(`Blocked "x"`, `a" & do shell script "id`)
	want := []string{
		"-e", "on run argv",
		"-e", `display notification (item 2 of argv) with title "keyhole" subtitle (item 1 of argv)`,
		"-e", "end run",
		"--", `Blocked "x"`, `a" & do shell script "id`,
	}
	if !slices.Equal(got, want) {
		t.Errorf("args = %q", got)
	}
}
