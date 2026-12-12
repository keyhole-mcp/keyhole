// Command testserver is an MCP stdio test server used by keyhole's tests.
package main

import (
	"context"
	"log"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mahe-fi/keyhole/internal/testserver/server"
)

func main() {
	if err := server.New().Run(context.Background(), &mcp.StdioTransport{}); err != nil {
		log.Fatal(err)
	}
}
