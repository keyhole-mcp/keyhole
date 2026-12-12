//go:build darwin

package harden

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

const helperEnv = "KEYHOLE_HARDEN_HELPER"

// TestMain runs the helper role: harden, then report the core limit.
func TestMain(m *testing.M) {
	if os.Getenv(helperEnv) == "1" {
		if err := Process(); err != nil {
			fmt.Println("error:", err)
			os.Exit(2)
		}
		var rl unix.Rlimit
		_ = unix.Getrlimit(unix.RLIMIT_CORE, &rl)
		fmt.Printf("core=%d/%d\n", rl.Cur, rl.Max)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestProcessHardensChild(t *testing.T) {
	cmd := exec.CommandContext(t.Context(), os.Args[0])
	cmd.Env = append(os.Environ(), helperEnv+"=1")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	line, rerr := bufio.NewReader(out).ReadString('\n')
	if err := cmd.Wait(); err != nil {
		t.Fatalf("helper: %v (output %q)", err, line)
	}
	if rerr != nil {
		t.Fatalf("reading helper output %q: %v", line, rerr)
	}
	if got := strings.TrimSpace(line); got != "core=0/0" {
		t.Fatalf("helper reported %q", got)
	}
}
