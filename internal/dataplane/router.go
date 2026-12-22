// Package dataplane serves the per-(profile, server) MCP endpoints to agent
// harnesses over local Streamable HTTP.
package dataplane

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/keyhole-mcp/keyhole/internal/config"
	"github.com/keyhole-mcp/keyhole/internal/events"
)

// Endpoint is one served MCP server: a proxy endpoint or the built-in server.
// Implementations must be comparable pointers: the router caches handlers per
// endpoint and rebuilds them when Lookup returns a different one.
type Endpoint interface {
	Server() *mcp.Server
}

// Registry resolves an endpoint and its bearer token. A missing endpoint is
// reported with ok false or an untyped nil ep.
type Registry interface {
	Lookup(profile, server string) (ep Endpoint, token string, ok bool)
	// Touch records activity on a profile (for pruning).
	Touch(profile string)
}

type handlers struct {
	ep        Endpoint
	stateless http.Handler
	stateful  http.Handler
}

// Handler is the data-plane http.Handler.
type Handler struct {
	http.Handler
	r *router
}

// CacheLen returns the number of cached endpoint handlers.
func (h *Handler) CacheLen() int {
	h.r.mu.Lock()
	defer h.r.mu.Unlock()
	return len(h.r.cache)
}

// DefaultSessionTimeout closes stateful sessions idle this long.
const DefaultSessionTimeout = 10 * time.Minute

// Option configures NewHandler.
type Option func(*router)

// WithSessionTimeout sets the idle timeout of stateful sessions.
func WithSessionTimeout(d time.Duration) Option { return func(r *router) { r.sessionTimeout = d } }

// WithReport reports refused requests as security events: a foreign Host
// or Origin, and a wrong (not a missing) token for an existing endpoint.
func WithReport(f events.ReportFunc) Option { return func(r *router) { r.report = f } }

type router struct {
	sessionTimeout time.Duration
	report         events.ReportFunc

	reg        Registry
	listenAddr string

	mu    sync.Mutex
	cache map[[2]string]*handlers
}

// NewHandler returns the data-plane handler. Checks run in order: Host and
// Origin (403), route and lookup (404), bearer token (401).
func NewHandler(reg Registry, listenAddr string, opts ...Option) *Handler {
	r := &router{reg: reg, listenAddr: listenAddr, cache: map[[2]string]*handlers{}, sessionTimeout: DefaultSessionTimeout}
	for _, o := range opts {
		o(r)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/p/{profile}/{server}/mcp", r.serve)
	return &Handler{r: r, Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if !hostAllowed(req.Host, listenAddr) || !originAllowed(req.Header.Get("Origin"), listenAddr) {
			if r.report != nil {
				r.report(events.DataplaneForbidden, events.Source{})
			}
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, req)
	})}
}

func (r *router) serve(w http.ResponseWriter, req *http.Request) {
	profile, server := req.PathValue("profile"), req.PathValue("server")
	ep, token, ok := r.reg.Lookup(profile, server)
	if !ok || ep == nil {
		r.evict(profile, server)
		http.NotFound(w, req)
		return
	}
	if auth := req.Header.Get("Authorization"); !bearerOK(auth, token) {
		// A request without a token is often a client probing for
		// authentication, not an attack; only a wrong token is reported.
		if auth != "" && r.report != nil {
			r.report(events.DataplaneBadToken, events.Source{Profile: profile, Server: server})
		}
		w.Header().Set("WWW-Authenticate", "Bearer")
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	r.reg.Touch(profile)
	h := r.handlersFor(profile, server, ep)
	if useStateless(req.Header.Get("MCP-Protocol-Version")) {
		h.stateless.ServeHTTP(w, req)
		return
	}
	h.stateful.ServeHTTP(w, req)
}

func (r *router) evict(profile, server string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.cache, [2]string{profile, server})
}

// handlersFor returns the cached handlers for ep. A different endpoint for
// the same (profile, server) replaces, and so drops, the old entry.
func (r *router) handlersFor(profile, server string, ep Endpoint) *handlers {
	r.mu.Lock()
	defer r.mu.Unlock()
	key := [2]string{profile, server}
	if h := r.cache[key]; h != nil && h.ep == ep {
		return h
	}
	get := func(*http.Request) *mcp.Server { return ep.Server() }
	h := &handlers{
		ep:        ep,
		stateless: mcp.NewStreamableHTTPHandler(get, &mcp.StreamableHTTPOptions{Stateless: true, PropagateRequestCancellation: true}),
		stateful:  mcp.NewStreamableHTTPHandler(get, &mcp.StreamableHTTPOptions{SessionTimeout: r.sessionTimeout}),
	}
	r.cache[key] = h
	return h
}

// inUseError is the address-in-use failure; it unwraps to EADDRINUSE.
type inUseError struct{ addr string }

func (e inUseError) Error() string {
	return fmt.Sprintf("listen %s: address already in use (another keyhole running? change \"listen\" in config.toml)", e.addr)
}

func (inUseError) Unwrap() error { return syscall.EADDRINUSE }

// Listen binds addr after checking it is a loopback address. An address in
// use is reported with a hint and unwraps to EADDRINUSE.
func Listen(addr string) (net.Listener, error) {
	if err := config.ValidateListen(addr); err != nil {
		return nil, fmt.Errorf("listen: %w", err)
	}
	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", addr)
	if err != nil {
		if errors.Is(err, syscall.EADDRINUSE) {
			return nil, inUseError{addr}
		}
		return nil, err
	}
	return ln, nil
}

// Serve listens on addr and serves h until ctx is cancelled, then shuts down
// gracefully.
func Serve(ctx context.Context, addr string, h http.Handler) error {
	ln, err := Listen(addr)
	if err != nil {
		return err
	}
	return ServeListener(ctx, ln, h)
}

// ServeListener serves h on ln until ctx is cancelled, then shuts down
// gracefully. It closes ln.
func ServeListener(ctx context.Context, ln net.Listener, h http.Handler) error {
	srv := &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		ErrorLog:          slog.NewLogLogger(slog.Default().Handler(), slog.LevelWarn),
	}
	done, stop := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		select {
		case <-ctx.Done():
		case <-stop:
			return
		}
		// ctx is already done here; keep its values, not its cancellation.
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		if srv.Shutdown(sctx) != nil {
			_ = srv.Close()
		}
	}()
	err := srv.Serve(ln)
	if errors.Is(err, http.ErrServerClosed) {
		<-done
		return nil
	}
	close(stop)
	return err
}
