// Package server builds the MCP server used by keyhole's tests.
package server

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type (
	echoEnvIn struct {
		Name string `json:"name"`
	}
	askUserIn struct {
		Question string `json:"question"`
	}
	slowIn struct {
		Ms int `json:"ms"`
	}
	empty struct{}
)

func text(s string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: s}}}
}

func elicitParams(question string) *mcp.ElicitParams {
	return &mcp.ElicitParams{
		Message: question,
		RequestedSchema: map[string]any{
			"type":       "object",
			"properties": map[string]any{"answer": map[string]any{"type": "string"}},
		},
	}
}

func answerText(res *mcp.ElicitResult) string {
	switch res.Action {
	case "accept":
		a, _ := res.Content["answer"].(string)
		return a
	case "decline":
		return "declined"
	default:
		return "cancelled"
	}
}

// serverOptions honors KEYHOLE_TESTSERVER_MAX_PROTOCOL, which restricts the
// protocol versions the server offers to those at or below the given one.
func serverOptions() *mcp.ServerOptions {
	max := os.Getenv("KEYHOLE_TESTSERVER_MAX_PROTOCOL")
	if max == "" {
		return nil
	}
	var vs []string
	for _, v := range mcp.SupportedProtocolVersions() {
		if v <= max {
			vs = append(vs, v)
		}
	}
	return &mcp.ServerOptions{SupportedProtocolVersions: vs}
}

// New returns a server with tools echo_env, ask_user, ask_user_push, slow, crash and
// add_tool, prompt greet and resource test://hello.
func New() *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "keyhole-testserver", Version: "0"}, serverOptions())

	mcp.AddTool(s, &mcp.Tool{Name: "echo_env", Description: "return an environment variable"},
		func(_ context.Context, _ *mcp.CallToolRequest, in echoEnvIn) (*mcp.CallToolResult, any, error) {
			return text(os.Getenv(in.Name)), nil, nil
		})

	mcp.AddTool(s, &mcp.Tool{Name: "argv0", Description: "return os.Args[0]"},
		func(context.Context, *mcp.CallToolRequest, empty) (*mcp.CallToolResult, any, error) {
			return text(os.Args[0]), nil, nil
		})

	mcp.AddTool(s, &mcp.Tool{Name: "cwd", Description: "return the working directory"},
		func(context.Context, *mcp.CallToolRequest, empty) (*mcp.CallToolResult, any, error) {
			d, err := os.Getwd()
			return text(d), nil, err
		})

	// ask_user: protocol 2026-07-28 style. The SDK fulfils the input request
	// on the server side for older clients.
	mcp.AddTool(s, &mcp.Tool{Name: "ask_user", Description: "elicit an answer from the user"},
		func(_ context.Context, req *mcp.CallToolRequest, in askUserIn) (*mcp.CallToolResult, any, error) {
			if r, ok := req.Params.InputResponses["q"].(*mcp.ElicitResult); ok {
				return text(answerText(r)), nil, nil
			}
			return &mcp.CallToolResult{
				InputRequests: mcp.InputRequestMap{"q": elicitParams(in.Question)},
				RequestState:  "ask_user",
			}, nil, nil
		})

	// ask_user_push: legacy style; valid only on sessions at or below 2025-11-25.
	mcp.AddTool(s, &mcp.Tool{Name: "ask_user_push", Description: "elicit an answer via a pushed request"},
		func(ctx context.Context, req *mcp.CallToolRequest, in askUserIn) (*mcp.CallToolResult, any, error) {
			res, err := req.Session.Elicit(ctx, elicitParams(in.Question))
			if err != nil {
				return nil, nil, err
			}
			return text(answerText(res)), nil, nil
		})

	mcp.AddTool(s, &mcp.Tool{Name: "slow", Description: "sleep in steps, reporting progress"},
		func(ctx context.Context, req *mcp.CallToolRequest, in slowIn) (*mcp.CallToolResult, any, error) {
			const steps = 10
			tok := req.Params.GetProgressToken()
			for i := 1; i <= steps; i++ {
				select {
				case <-ctx.Done():
					return nil, nil, ctx.Err()
				case <-time.After(time.Duration(in.Ms) * time.Millisecond / steps):
				}
				if tok != nil {
					_ = req.Session.NotifyProgress(ctx, &mcp.ProgressNotificationParams{
						ProgressToken: tok, Progress: float64(i), Total: steps,
					})
				}
			}
			return text("done"), nil, nil
		})

	mcp.AddTool(s, &mcp.Tool{Name: "crash", Description: "exit the process"},
		func(context.Context, *mcp.CallToolRequest, empty) (*mcp.CallToolResult, any, error) {
			os.Exit(3)
			return nil, nil, nil
		})

	mcp.AddTool(s, &mcp.Tool{Name: "add_tool", Description: "register late_tool at runtime"},
		func(context.Context, *mcp.CallToolRequest, empty) (*mcp.CallToolResult, any, error) {
			mcp.AddTool(s, &mcp.Tool{Name: "late_tool", Description: "added at runtime"},
				func(context.Context, *mcp.CallToolRequest, empty) (*mcp.CallToolResult, any, error) {
					return text("late"), nil, nil
				})
			return text("added"), nil, nil
		})

	s.AddPrompt(&mcp.Prompt{Name: "greet", Arguments: []*mcp.PromptArgument{{Name: "name", Required: true}}},
		func(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
			return &mcp.GetPromptResult{Messages: []*mcp.PromptMessage{{
				Role:    "user",
				Content: &mcp.TextContent{Text: fmt.Sprintf("Hello, %s!", req.Params.Arguments["name"])},
			}}}, nil
		})

	s.AddResource(&mcp.Resource{Name: "hello", URI: "test://hello", MIMEType: "text/plain"},
		func(_ context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
			return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{
				{URI: "test://hello", MIMEType: "text/plain", Text: "hello"},
			}}, nil
		})
	return s
}
