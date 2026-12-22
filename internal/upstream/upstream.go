// Package upstream connects keyhole, as an MCP client, to a backend server
// over stdio or Streamable HTTP.
package upstream

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/keyhole-mcp/keyhole/internal/spec"
	"github.com/keyhole-mcp/keyhole/internal/version"
)

// terminateDuration is the stdio shutdown grace period before SIGTERM.
var terminateDuration = 5 * time.Second

// Handlers receive server-initiated traffic from the backend. Nil fields are
// ignored.
type Handlers struct {
	Elicit      func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error)
	Progress    func(context.Context, *mcp.ProgressNotificationClientRequest)
	ListChanged func(kind string) // "tools", "prompts" or "resources"
	// RedirectRefused is called when an HTTP backend redirects to another
	// origin and keyhole refuses to follow.
	RedirectRefused func()
}

// Connect starts (stdio) or dials (http) the backend and initializes an MCP
// session. For stdio, exe is the approved executable to run; when empty the
// command is looked up on PATH. Ignored for http.
func Connect(ctx context.Context, name string, r spec.Resolved, exe string, h Handlers) (*mcp.ClientSession, error) {
	opts := &mcp.ClientOptions{
		// No roots and no sampling: keyhole does not proxy them. Elicitation
		// is added by the SDK because a handler is set.
		Capabilities:                &mcp.ClientCapabilities{},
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
		cmd, err := command(r, exe)
		if err != nil {
			return nil, fmt.Errorf("connect %s: %w", name, err)
		}
		t = &stderrTransport{
			inner: &mcp.CommandTransport{Command: cmd, TerminateDuration: terminateDuration},
			cmd:   cmd,
			log:   slog.With("server", name),
		}
	} else {
		hc, err := newHTTPClient(r.URL.Reveal(), r.Headers, h.RedirectRefused)
		if err != nil {
			return nil, fmt.Errorf("connect %s: %w", name, err)
		}
		t = &mcp.StreamableClientTransport{Endpoint: r.URL.Reveal(), HTTPClient: hc}
	}
	// On failure the SDK closes the session, which terminates and reaps a
	// stdio child.
	cs, err := client.Connect(ctx, t, nil)
	if err != nil {
		return nil, sanitize("connect", name, r, err)
	}
	return cs, nil
}

// connectError names the server instead of echoing the underlying error text,
// which for HTTP backends embeds the request URL (and so possibly a token).
// errors.Is on the cause still works; the cause itself is not exposed.
type connectError struct {
	msg   string
	body  string // sanitized message without the "<verb> <name>: " prefix
	cause error
}

func (e *connectError) Error() string        { return e.msg }
func (e *connectError) Is(target error) bool { return errors.Is(e.cause, target) }

// SanitizeError wraps an error from an upstream session (Connect or later
// calls) as "server <name>: ...", removing the backend URL, its query and any
// userinfo from the message. errors.Is on the cause still works. Use it before
// logging an upstream error or returning it downstream.
func SanitizeError(name string, r spec.Resolved, err error) error {
	var ce *connectError
	if errors.As(err, &ce) { // already sanitized: re-prefix instead of nesting
		return &connectError{msg: fmt.Sprintf("server %s: %s", name, ce.body), body: ce.body, cause: ce.cause}
	}
	return sanitize("server", name, r, err)
}

// sanitize wraps err for return to callers, removing the backend URL, its
// query and any userinfo from the message, prefixed with verb and name.
func sanitize(verb, name string, r spec.Resolved, err error) error {
	msg := err.Error()
	if r.Command == "" {
		for _, p := range urlSecretForms(r.URL.Reveal()) {
			msg = strings.ReplaceAll(msg, p, "<server url>")
		}
	}
	return &connectError{msg: fmt.Sprintf("%s %s: %s", verb, name, msg), body: msg, cause: err}
}

// urlSecretForms lists the strings under which a backend URL, or a secret
// part of it, can show up in an error message: the raw URL and its
// url.Parse-derived renderings (re-encoded, userinfo masked or removed), its
// userinfo, password, path and query in escaped and unescaped form, each also
// query-escaped, path-escaped and Go-quoted. Longest first, so that a whole
// URL is replaced before its parts.
func urlSecretForms(raw string) []string {
	base := []string{raw}
	if u, err := url.Parse(raw); err == nil {
		base = append(base, u.String(), u.Redacted(), u.RawQuery, u.Path, u.EscapedPath())
		if q, err := url.QueryUnescape(u.RawQuery); err == nil {
			base = append(base, q)
		}
		for _, vs := range u.Query() {
			base = append(base, vs...)
		}
		if u.User != nil {
			base = append(base, u.User.String())
			if pw, ok := u.User.Password(); ok {
				base = append(base, pw)
				masked := *u
				masked.User = url.UserPassword(u.User.Username(), "***") // net/http's form
				base = append(base, masked.String())
			}
		}
		bare := *u
		bare.User, bare.Fragment = nil, ""
		base = append(base, bare.String())
		bare.RawQuery = ""
		base = append(base, bare.String())
	}
	seen := map[string]bool{}
	var forms []string
	for _, b := range base {
		for _, f := range []string{b, url.QueryEscape(b), url.PathEscape(b), strings.Trim(strconv.Quote(b), `"`)} {
			// Skip "" and "/": an empty or root path is not a secret and
			// replacing it would mangle every message.
			if len(f) > 1 && !seen[f] {
				seen[f] = true
				forms = append(forms, f)
			}
		}
	}
	sort.Slice(forms, func(i, j int) bool { return len(forms[i]) > len(forms[j]) })
	return forms
}

func command(r spec.Resolved, exe string) (*exec.Cmd, error) {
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
		Env:  append([]string{}, r.Env...), // never nil: nil would inherit the daemon environment
		Dir:  r.Cwd,
	}
	return cmd, nil
}

// stderrTransport wraps CommandTransport to route the child's stderr to slog
// line by line, at Info with the server name. Stderr is an os.Pipe so that the read side sees EOF when the
// child exits and can flush a trailing unterminated line.
type stderrTransport struct {
	inner *mcp.CommandTransport
	cmd   *exec.Cmd
	log   *slog.Logger
}

func (t *stderrTransport) Connect(ctx context.Context) (mcp.Connection, error) {
	pr, pw, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	t.cmd.Stderr = pw
	conn, err := t.inner.Connect(ctx)
	_ = pw.Close() // the child holds its own copy
	if err != nil {
		_ = pr.Close()
		return nil, err
	}
	go logLines(pr, t.log)
	return conn, nil
}

func logLines(r *os.File, log *slog.Logger) {
	defer func() { _ = r.Close() }()
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 4096), 64<<10)
	for sc.Scan() {
		log.Info("stderr", "line", sc.Text())
	}
	_, _ = io.Copy(io.Discard, r) // keep draining if a line exceeded the limit
}
