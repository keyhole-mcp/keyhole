// Package upstream connects keyhole, as an MCP client, to a backend server
// over stdio or Streamable HTTP.
package upstream

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"os/exec"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mahe-fi/keyhole/internal/spec"
	"github.com/mahe-fi/keyhole/internal/version"
)

// upstreamProtocolVersion is the newest protocol version in which servers
// push elicitation requests; later versions require multi round-trip input
// requests, which the proxy does not relay.
const upstreamProtocolVersion = "2025-11-25"

// Handlers receive server-initiated traffic from the backend. Nil fields are
// ignored.
type Handlers struct {
	Elicit      func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error)
	Progress    func(context.Context, *mcp.ProgressNotificationClientRequest)
	ListChanged func(kind string) // "tools", "prompts" or "resources"
}

// Connect starts (stdio) or dials (http) the backend and initializes an MCP
// session. For stdio, exe is the approved executable to run; when empty the
// command is looked up on PATH. Ignored for http.
func Connect(ctx context.Context, name string, r spec.Resolved, exe string, h Handlers) (*mcp.ClientSession, error) {
	opts := &mcp.ClientOptions{
		ElicitationHandler:          h.Elicit,
		ProgressNotificationHandler: h.Progress,
	}
	if h.ListChanged != nil {
		opts.ToolListChangedHandler = func(context.Context, *mcp.ToolListChangedRequest) { h.ListChanged("tools") }
		opts.PromptListChangedHandler = func(context.Context, *mcp.PromptListChangedRequest) { h.ListChanged("prompts") }
		opts.ResourceListChangedHandler = func(context.Context, *mcp.ResourceListChangedRequest) { h.ListChanged("resources") }
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "keyhole", Version: version.Version}, opts)

	var t mcp.Transport
	if r.Command != "" {
		cmd, err := command(name, r, exe)
		if err != nil {
			return nil, err
		}
		t = &mcp.CommandTransport{Command: cmd}
	} else {
		t = &mcp.StreamableClientTransport{
			Endpoint:   r.URL.Reveal(),
			HTTPClient: &http.Client{Transport: headerRT{base: http.DefaultTransport, headers: r.Headers}},
		}
	}
	return client.Connect(ctx, t, &mcp.ClientSessionOptions{ProtocolVersion: upstreamProtocolVersion})
}

func command(name string, r spec.Resolved, exe string) (*exec.Cmd, error) {
	if exe == "" {
		p, err := exec.LookPath(r.Command)
		if err != nil {
			return nil, err
		}
		exe = p
	}
	cmd := &exec.Cmd{
		Path: exe,
		Args: append([]string{r.Command}, r.Args...),
		Env:  r.Env,
		Dir:  r.Cwd,
	}
	cmd.Stderr = &lineLogger{log: slog.With("server", name)}
	return cmd, nil
}

// lineLogger logs each complete line written to it at debug level. exec
// serializes writes to Stderr, so no locking is needed.
type lineLogger struct {
	log *slog.Logger
	buf []byte
}

func (l *lineLogger) Write(p []byte) (int, error) {
	l.buf = append(l.buf, p...)
	for {
		i := bytes.IndexByte(l.buf, '\n')
		if i < 0 {
			break
		}
		l.log.Debug("stderr", "line", string(bytes.TrimRight(l.buf[:i], "\r")))
		l.buf = l.buf[i+1:]
	}
	if len(l.buf) > 64<<10 { // unterminated flood: flush
		l.log.Debug("stderr", "line", string(l.buf))
		l.buf = nil
	}
	return len(p), nil
}
