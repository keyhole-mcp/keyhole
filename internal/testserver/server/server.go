// Package server builds the MCP server used by keyhole's tests.
package server

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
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

// New returns a server with tools echo_env, argv0, cwd, ask_user, ask_twice,
// ask_user_push, slow, cancelled, client_caps, crash and add_tool, prompt
// greet and confirm, and resource test://hello.
func New() *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "keyhole-testserver", Version: "0"}, serverOptions())
	var cancelled atomic.Int32 // slow calls that observed ctx.Done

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

	// ask_twice: two input-request rounds in one call; the request state
	// carries the first answer into the second round.
	mcp.AddTool(s, &mcp.Tool{Name: "ask_twice", Description: "elicit two answers in sequence"},
		func(_ context.Context, req *mcp.CallToolRequest, _ empty) (*mcp.CallToolResult, any, error) {
			p := req.Params
			if r, ok := p.InputResponses["q2"].(*mcp.ElicitResult); ok && strings.HasPrefix(p.RequestState, "2:") {
				return text(strings.TrimPrefix(p.RequestState, "2:") + "," + answerText(r)), nil, nil
			}
			if r, ok := p.InputResponses["q1"].(*mcp.ElicitResult); ok && p.RequestState == "1" {
				return &mcp.CallToolResult{
					InputRequests: mcp.InputRequestMap{"q2": elicitParams("second?")},
					RequestState:  "2:" + answerText(r),
				}, nil, nil
			}
			return &mcp.CallToolResult{
				InputRequests: mcp.InputRequestMap{"q1": elicitParams("first?")},
				RequestState:  "1",
			}, nil, nil
		})

	// client_caps reports which client capabilities the caller advertised.
	mcp.AddTool(s, &mcp.Tool{Name: "client_caps", Description: "report the caller's client capabilities"},
		func(_ context.Context, req *mcp.CallToolRequest, _ empty) (*mcp.CallToolResult, any, error) {
			c := req.ClientCapabilities()
			if c == nil {
				c = &mcp.ClientCapabilities{}
			}
			// Roots and sampling are deprecated; tests assert keyhole does
			// not advertise them.
			b, err := json.Marshal(map[string]bool{
				"roots":       c.RootsV2 != nil,  //nolint:staticcheck // see above
				"sampling":    c.Sampling != nil, //nolint:staticcheck // see above
				"elicitation": c.Elicitation != nil,
			})
			return text(string(b)), nil, err
		})

	mcp.AddTool(s, &mcp.Tool{Name: "cancelled", Description: "count slow calls that saw cancellation"},
		func(context.Context, *mcp.CallToolRequest, empty) (*mcp.CallToolResult, any, error) {
			return text(fmt.Sprint(cancelled.Load())), nil, nil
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
					cancelled.Add(1)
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

	s.AddPrompt(&mcp.Prompt{Name: "confirm", Description: "elicit a confirmation"},
		func(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
			r, ok := req.Params.InputResponses["c"].(*mcp.ElicitResult)
			if !ok {
				return &mcp.GetPromptResult{
					InputRequests: mcp.InputRequestMap{"c": elicitParams("confirm?")},
					RequestState:  "confirm",
				}, nil
			}
			return &mcp.GetPromptResult{Messages: []*mcp.PromptMessage{{
				Role: "user", Content: &mcp.TextContent{Text: "confirmed: " + answerText(r)},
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
