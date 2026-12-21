// Package proxy exposes one upstream backend of one profile as an MCP server:
// it mirrors the backend's tools, prompts and resources, forwards requests,
// translates upstream elicitation into input requests and relays progress.
package proxy

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/keyhole-mcp/keyhole/internal/backend"
	"github.com/keyhole-mcp/keyhole/internal/version"
)

var errClosed = errors.New("keyhole: endpoint closed")

// Endpoint is the MCP server facing the agent harness for one (profile,
// server) pair.
type Endpoint struct {
	m   *backend.Manager
	d   backend.Def
	ttl time.Duration
	srv *mcp.Server

	now        func() time.Time // expiry clock for parked calls
	afterBegin func()           // test hook
	beforeEnd  func()           // test hook

	ctx    context.Context // lives until Close; parent of background work
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu     sync.Mutex
	closed bool
	calls  map[*call]struct{}
	parked map[string]*parked

	mirror mirror
}

// New creates the endpoint for d. Parked elicitations expire after elicitTTL.
// Nothing is started until the first request.
func New(m *backend.Manager, d backend.Def, elicitTTL time.Duration) *Endpoint {
	ctx, cancel := context.WithCancel(context.Background())
	e := &Endpoint{
		m: m, d: d, ttl: elicitTTL, now: time.Now, ctx: ctx, cancel: cancel,
		calls: map[*call]struct{}{}, parked: map[string]*parked{},
	}
	e.mirror.init()
	e.srv = mcp.NewServer(&mcp.Implementation{Name: "keyhole/" + d.Key.Server, Version: version.Version},
		&mcp.ServerOptions{Capabilities: &mcp.ServerCapabilities{
			Tools:     &mcp.ToolCapabilities{ListChanged: true},
			Prompts:   &mcp.PromptCapabilities{ListChanged: true},
			Resources: &mcp.ResourceCapabilities{ListChanged: true},
		}})
	e.srv.AddReceivingMiddleware(e.middleware)
	return e
}

// Server returns the MCP server to mount on a transport.
func (e *Endpoint) Server() *mcp.Server { return e.srv }

// Close cancels running and parked calls, waits for them to release the
// backend, and makes later requests fail.
func (e *Endpoint) Close() {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return
	}
	e.closed = true
	for id, p := range e.parked {
		p.timer.Stop()
		delete(e.parked, id)
	}
	for c := range e.calls {
		c.cancel()
	}
	e.mu.Unlock()
	e.cancel()
	e.wg.Wait()
}

func (e *Endpoint) isClosed() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.closed
}

func (e *Endpoint) listener() backend.Listener {
	return backend.Listener{ListChanged: e.onListChanged}
}

// acquire returns the running backend; pair with e.m.Release(e.d.Key).
func (e *Endpoint) acquire(ctx context.Context) (*backend.Backend, error) {
	if e.isClosed() {
		return nil, errClosed
	}
	return e.m.Acquire(ctx, e.d, e.listener())
}

// kindOf maps a request method to the mirrored list it depends on.
var kindOf = map[string]string{
	"tools/list": "tools", "tools/call": "tools",
	"prompts/list": "prompts", "prompts/get": "prompts",
	"resources/list": "resources", "resources/templates/list": "resources", "resources/read": "resources",
}

// middleware keeps the mirror current before list and call requests and
// releases calls parked for a request that failed. It wraps the SDK's
// multi-round-trip middleware, so a pre-2026 client's failed elicitation
// round (the SDK answers it inside the request) is seen here as an error.
func (e *Endpoint) middleware(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		kind, ok := kindOf[method]
		if !ok {
			return next(ctx, method, req)
		}
		if e.isClosed() {
			return nil, errClosed
		}
		isList := method == "tools/list" || method == "prompts/list" ||
			method == "resources/list" || method == "resources/templates/list"
		// A list request without a cursor refreshes the mirror; other
		// requests only need one successful sync first.
		if isList && !hasCursor(req) || !e.mirror.synced(kind) {
			if err := e.sync(ctx, kind); err != nil {
				return nil, err
			}
		}
		if isList {
			return next(ctx, method, req)
		}
		tr := &tracker{}
		res, err := next(withTracker(ctx, tr), method, req)
		if err != nil {
			e.abort(tr.ids())
		}
		return res, err
	}
}

func hasCursor(req mcp.Request) bool {
	switch p := req.GetParams().(type) {
	case *mcp.ListToolsParams:
		return p != nil && p.Cursor != ""
	case *mcp.ListPromptsParams:
		return p != nil && p.Cursor != ""
	case *mcp.ListResourcesParams:
		return p != nil && p.Cursor != ""
	case *mcp.ListResourceTemplatesParams:
		return p != nil && p.Cursor != ""
	}
	return false
}

// canElicit reports whether the downstream client can answer elicitations.
func canElicit(c *mcp.ClientCapabilities) bool { return c != nil && c.Elicitation != nil }

// progressToken returns the downstream request's progress token, if any.
func progressToken(p mcp.Params) any {
	if p == nil {
		return nil
	}
	return p.GetMeta()["progressToken"]
}

// progressMeta is the _meta of an upstream request carrying token tok.
func progressMeta(tok string) mcp.Meta {
	if tok == "" {
		return nil
	}
	return mcp.Meta{"progressToken": tok}
}

func (e *Endpoint) callTool(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	p := req.Params
	args := p.Arguments
	o := e.forward(ctx, request{
		t:         target{"tools/call", p.Name},
		state:     p.RequestState,
		responses: p.InputResponses,
		session:   req.Session,
		progress:  progressToken(p),
		canElicit: canElicit(req.ClientCapabilities()),
		up: func(ctx context.Context, cs *mcp.ClientSession, tok string) (mcp.Result, error) {
			up := &mcp.CallToolParams{Name: p.Name, Meta: progressMeta(tok)}
			if len(args) > 0 {
				up.Arguments = args
			}
			r, err := cs.CallTool(ctx, up)
			if err != nil {
				return nil, err
			}
			return r, nil
		},
	})
	switch {
	case errors.Is(o.err, errUnknownState):
		r := &mcp.CallToolResult{}
		r.SetError(o.err)
		return r, nil
	case o.err != nil:
		return nil, o.err
	case o.input != nil:
		return &mcp.CallToolResult{InputRequests: mcp.InputRequestMap{inputID: o.input}, RequestState: o.state}, nil
	}
	return o.res.(*mcp.CallToolResult), nil
}

func (e *Endpoint) getPrompt(ctx context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
	p := req.Params
	o := e.forward(ctx, request{
		t:         target{"prompts/get", p.Name},
		state:     p.RequestState,
		responses: p.InputResponses,
		session:   req.Session,
		progress:  progressToken(p),
		canElicit: canElicit(req.ClientCapabilities()),
		up: func(ctx context.Context, cs *mcp.ClientSession, tok string) (mcp.Result, error) {
			r, err := cs.GetPrompt(ctx, &mcp.GetPromptParams{Name: p.Name, Arguments: p.Arguments, Meta: progressMeta(tok)})
			if err != nil {
				return nil, err
			}
			return r, nil
		},
	})
	switch {
	case o.err != nil:
		return nil, o.err
	case o.input != nil:
		return &mcp.GetPromptResult{InputRequests: mcp.InputRequestMap{inputID: o.input}, RequestState: o.state}, nil
	}
	return o.res.(*mcp.GetPromptResult), nil
}

func (e *Endpoint) readResource(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
	p := req.Params
	o := e.forward(ctx, request{
		t:         target{"resources/read", p.URI},
		state:     p.RequestState,
		responses: p.InputResponses,
		session:   req.Session,
		progress:  progressToken(p),
		canElicit: canElicit(req.ClientCapabilities()),
		up: func(ctx context.Context, cs *mcp.ClientSession, tok string) (mcp.Result, error) {
			r, err := cs.ReadResource(ctx, &mcp.ReadResourceParams{URI: p.URI, Meta: progressMeta(tok)})
			if err != nil {
				return nil, err
			}
			return r, nil
		},
	})
	switch {
	case o.err != nil:
		return nil, o.err
	case o.input != nil:
		return &mcp.ReadResourceResult{InputRequests: mcp.InputRequestMap{inputID: o.input}, RequestState: o.state}, nil
	}
	return o.res.(*mcp.ReadResourceResult), nil
}
