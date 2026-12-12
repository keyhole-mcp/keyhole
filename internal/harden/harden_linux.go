//go:build linux

package harden

import (
	"fmt"

	"golang.org/x/sys/unix"
)

// Process marks the process non-dumpable (blocks ptrace attach and
// /proc/<pid>/mem access by same-user processes) and disables core dumps.
// Dumpable resets on execve, so spawned backends are unaffected.
func Process() error {
	if err := unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0); err != nil {
		return fmt.Errorf("prctl PR_SET_DUMPABLE: %w", err)
	}
	if err := unix.Setrlimit(unix.RLIMIT_CORE, &unix.Rlimit{Cur: 0, Max: 0}); err != nil {
		return fmt.Errorf("setrlimit RLIMIT_CORE: %w", err)
	}
	return nil
}
