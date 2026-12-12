// Package dataplane serves the per-(profile, server) MCP endpoints to agent
// harnesses over local Streamable HTTP.
package dataplane

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mahe-fi/keyhole/internal/proxy"
)

// Registry resolves an endpoint and its bearer token.
type Registry interface {
	Lookup(profile, server string) (ep *proxy.Endpoint, token string, ok bool)
	// Touch records activity on a profile (for pruning).
	Touch(profile string)
}

type handlers struct {
	ep        *proxy.Endpoint
	stateless http.Handler
	stateful  http.Handler
}

type router struct {
	reg        Registry
	listenAddr string

	mu    sync.Mutex
	cache map[[2]string]*handlers
}

// NewHandler returns the data-plane handler. Checks run in order: Host and
// Origin (403), route and lookup (404), bearer token (401).
func NewHandler(reg Registry, listenAddr string) http.Handler {
	r := &router{reg: reg, listenAddr: listenAddr, cache: map[[2]string]*handlers{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/p/{profile}/{server}/mcp", r.serve)
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if !hostAllowed(req.Host, listenAddr) || !originAllowed(req.Header.Get("Origin"), listenAddr) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, req)
	})
}

func (r *router) serve(w http.ResponseWriter, req *http.Request) {
	profile, server := req.PathValue("profile"), req.PathValue("server")
	ep, token, ok := r.reg.Lookup(profile, server)
	if !ok || ep == nil {
		http.NotFound(w, req)
		return
	}
	if !bearerOK(req.Header.Get("Authorization"), token) {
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

// handlersFor returns the cached handlers for ep. A different endpoint for
// the same (profile, server) replaces, and so drops, the old entry.
func (r *router) handlersFor(profile, server string, ep *proxy.Endpoint) *handlers {
	r.mu.Lock()
	defer r.mu.Unlock()
	key := [2]string{profile, server}
	if h := r.cache[key]; h != nil && h.ep == ep {
		return h
	}
	get := func(*http.Request) *mcp.Server { return ep.Server() }
	h := &handlers{
		ep:        ep,
		stateless: mcp.NewStreamableHTTPHandler(get, &mcp.StreamableHTTPOptions{Stateless: true}),
		stateful:  mcp.NewStreamableHTTPHandler(get, &mcp.StreamableHTTPOptions{}),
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

// Serve listens on addr and serves h until ctx is cancelled, then shuts down
// gracefully.
func Serve(ctx context.Context, addr string, h http.Handler) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		if errors.Is(err, syscall.EADDRINUSE) {
			return inUseError{addr}
		}
		return err
	}
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second}
	done, stop := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		select {
		case <-ctx.Done():
		case <-stop:
			return
		}
		sctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if srv.Shutdown(sctx) != nil {
			_ = srv.Close()
		}
	}()
	err = srv.Serve(ln)
	if errors.Is(err, http.ErrServerClosed) {
		<-done
		return nil
	}
	close(stop)
	return err
}
