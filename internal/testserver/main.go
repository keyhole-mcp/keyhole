// Command testserver is an MCP stdio test server used by keyhole's tests.
//
// KEYHOLE_TESTSERVER_MODE selects misbehavior: "partial-stderr" exits stderr
// with an unterminated line; "garbage" writes non-JSON to stdout and sleeps
// (its pid goes to KEYHOLE_TESTSERVER_PIDFILE). KEYHOLE_TESTSERVER_EXIT_DELAY_MS
// delays the exit after stdin closes, like a backend that is slow to stop.
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"strconv"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/keyhole-mcp/keyhole/internal/testserver/server"
)

func main() {
	fmt.Fprintln(os.Stderr, "testserver: started")
	switch os.Getenv("KEYHOLE_TESTSERVER_MODE") {
	case "partial-stderr":
		fmt.Fprint(os.Stderr, "no newline")
	case "garbage":
		if f := os.Getenv("KEYHOLE_TESTSERVER_PIDFILE"); f != "" {
			_ = os.WriteFile(f, []byte(strconv.Itoa(os.Getpid())), 0o600)
		}
		fmt.Println("this is not json")
		time.Sleep(time.Minute)
		return
	}
	err := server.New().Run(context.Background(), &mcp.StdioTransport{})
	if ms, _ := strconv.Atoi(os.Getenv("KEYHOLE_TESTSERVER_EXIT_DELAY_MS")); ms > 0 {
		time.Sleep(time.Duration(ms) * time.Millisecond)
	}
	if err != nil {
		log.Fatal(err)
	}
}
