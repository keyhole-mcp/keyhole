//go:build darwin

package approval

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// osascript is run by absolute path, never looked up on the daemon's PATH:
// a fake osascript first on PATH must not be the one run.
func TestOsascriptCommandIgnoresPATH(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "osascript"), []byte("#!/bin/sh\necho approve\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	cmd := osascriptCommand(context.Background(), Dialog{Headline: "h"})
	if cmd.Path != "/usr/bin/osascript" || len(cmd.Args) == 0 || cmd.Args[0] != "/usr/bin/osascript" {
		t.Fatalf("command path %q args[0] %q, want /usr/bin/osascript", cmd.Path, cmd.Args)
	}
}

// A missing osascript is reported as ErrNoGUI.
func TestOsascriptMissingIsNoGUI(t *testing.T) {
	old := newOsascript
	t.Cleanup(func() { newOsascript = old })
	newOsascript = func(ctx context.Context, _ Dialog) *exec.Cmd {
		return exec.CommandContext(ctx, filepath.Join(t.TempDir(), "osascript"))
	}
	if _, err := (GUI{}).Ask(context.Background(), Request{Server: "s"}); !errors.Is(err, ErrNoGUI) {
		t.Fatalf("err = %v, want ErrNoGUI", err)
	}
}
