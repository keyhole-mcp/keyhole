//go:build linux

package harden

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

const helperEnv = "KEYHOLE_HARDEN_HELPER"

// TestMain runs the helper role: harden, report, then wait on stdin so the
// parent can probe /proc/<pid>.
func TestMain(m *testing.M) {
	if os.Getenv(helperEnv) == "1" {
		if err := Process(); err != nil {
			fmt.Println("error:", err)
			os.Exit(2)
		}
		d, _ := unix.PrctlRetInt(unix.PR_GET_DUMPABLE, 0, 0, 0, 0)
		var rl unix.Rlimit
		_ = unix.Getrlimit(unix.RLIMIT_CORE, &rl)
		fmt.Printf("dumpable=%d core=%d/%d\n", d, rl.Cur, rl.Max)
		buf := make([]byte, 1)
		_, _ = os.Stdin.Read(buf)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestProcessHardensChild(t *testing.T) {
	cmd := exec.CommandContext(t.Context(), os.Args[0])
	cmd.Env = append(os.Environ(), helperEnv+"=1", "KEYHOLE_HARDEN_SECRET=x")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stdin.Close(); _ = cmd.Wait() }()

	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatalf("reading helper output %q: %v", line, err)
	}
	if got := strings.TrimSpace(line); got != "dumpable=0 core=0/0" {
		t.Fatalf("helper reported %q", got)
	}

	// The owner of /proc/<pid>/ becomes root, so same-user reads fail.
	deadline := time.Now().Add(2 * time.Second)
	for {
		_, err = os.ReadFile(fmt.Sprintf("/proc/%d/environ", cmd.Process.Pid))
		if errors.Is(err, syscall.EACCES) || errors.Is(err, os.ErrPermission) || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !errors.Is(err, os.ErrPermission) {
		if os.Geteuid() == 0 {
			t.Skip("running as root")
		}
		t.Fatalf("reading environ: want permission denied, got %v", err)
	}
}
