//go:build integration

package e2e

import (
	"os/exec"
	"testing"
	"time"
)

// A process that exits before it is ready must produce an error promptly and
// must not hang the cleanup.
func TestWaitReadyReturnsWhenProcessExitsEarly(t *testing.T) {
	p, err := startProc(exec.CommandContext(t.Context(), "sh", "-c", "exit 3"))
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- p.waitReady("/nonexistent/control.sock", 30*time.Second) }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("want error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("waitReady hung after the process exited")
	}
	cleaned := make(chan struct{})
	go func() { p.kill(); close(cleaned) }()
	select {
	case <-cleaned:
	case <-time.After(5 * time.Second):
		t.Fatal("kill hung on an exited process")
	}
}
