//go:build darwin

package harden

import (
	"fmt"

	"golang.org/x/sys/unix"
)

// Process denies debugger attach (PT_DENY_ATTACH) and disables core dumps.
func Process() error {
	if err := unix.PtraceDenyAttach(); err != nil {
		return fmt.Errorf("ptrace PT_DENY_ATTACH: %w", err)
	}
	if err := unix.Setrlimit(unix.RLIMIT_CORE, &unix.Rlimit{Cur: 0, Max: 0}); err != nil {
		return fmt.Errorf("setrlimit RLIMIT_CORE: %w", err)
	}
	return nil
}
