// Command keyhole is the keyhole daemon and client CLI.
package main

import (
	"fmt"
	"os"
)

func main() {
	err := newRootCmd().Execute()
	if err == nil {
		return
	}
	if msg := err.Error(); msg != "" {
		fmt.Fprintf(os.Stderr, "keyhole: %s\n", msg)
	}
	os.Exit(exitCode(err))
}
