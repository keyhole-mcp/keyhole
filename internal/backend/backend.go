package backend

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/keyhole-mcp/keyhole/internal/approval"
	"github.com/keyhole-mcp/keyhole/internal/events"
	"github.com/keyhole-mcp/keyhole/internal/spec"
	"github.com/keyhole-mcp/keyhole/internal/upstream"
)

const (
	backoffBase = time.Second
	backoffMax  = 30 * time.Second
	// stableUptime is how long a connection must have stayed up for a later
	// crash to start the backoff over from backoffBase.
	stableUptime = 30 * time.Second
)

// Key identifies a server within a profile.
type Key struct{ Profile, Server string }

// Listener receives backend notifications for one endpoint.
type Listener struct {
	ListChanged func(kind string)
}

// Backend is one upstream MCP server shared by the endpoints that acquired it.
type Backend struct {
	name     string
	primary  Key
	shared   bool
	inflight InFlight
	m        *Manager

	mu          sync.Mutex
	sess        *mcp.ClientSession // current, or the last one after a stop or crash
	running     bool
	retired     bool
	scrub       spec.Resolved // just enough for SanitizeError (URL is redacted)
	stamp       string
	lastUsed    time.Time
	connectedAt time.Time
	lastFailure time.Time
	failures    int
	attempt     *attempt
	holders     map[Key]int
	listeners   map[Key]Listener
}

// attempt is one in-progress connect that concurrent Acquires wait for.
type attempt struct {
	done chan struct{}
	err  error
}

// scrubOf keeps only what SanitizeError needs: whether the server is stdio and
// its (redacted) URL. No env, args or header values are retained.
func scrubOf(r spec.Resolved) spec.Resolved {
	out := spec.Resolved{URL: r.URL}
	if r.Command != "" {
		out.Command = "stdio"
	}
	return out
}

// String is the server name; a Backend never prints anything else.
func (b *Backend) String() string { return b.name }

// GoString implements fmt.GoStringer.
func (b *Backend) GoString() string { return "backend.Backend(" + b.name + ")" }

// Format implements fmt.Formatter so no verb dumps fields.
func (b *Backend) Format(f fmt.State, _ rune) { _, _ = f.Write([]byte(b.name)) }

// LogValue implements slog.LogValuer.
func (b *Backend) LogValue() slog.Value { return slog.StringValue(b.name) }

// Session returns the backend's MCP session. After a crash or idle stop it
// is the closed session, so calls fail instead of panicking; Acquire again.
func (b *Backend) Session() *mcp.ClientSession {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.sess
}

// Touch marks the backend as used now.
func (b *Backend) Touch() {
	now := b.m.deps.Now()
	b.mu.Lock()
	b.lastUsed = now
	b.mu.Unlock()
}

// InFlight returns the call tracker of this backend.
func (b *Backend) InFlight() *InFlight { return &b.inflight }

// Err wraps an error from the backend's session as "server <name>: ...",
// without the backend URL. Use it for every upstream error that is logged or
// returned downstream.
func (b *Backend) Err(err error) error {
	if err == nil {
		return nil
	}
	b.mu.Lock()
	r := b.scrub
	b.mu.Unlock()
	return upstream.SanitizeError(b.name, r, err)
}

// handlers routes the backend's server-initiated traffic. d is the
// definition this connection was started for; a refused redirect is reported
// under its key and project.
func (b *Backend) handlers(d Def) upstream.Handlers {
	var redirect func()
	if report := b.m.deps.Report; report != nil {
		src := events.Source{Profile: d.Key.Profile, Server: d.Key.Server, Project: d.ProjectDir}
		redirect = func() { report(events.RedirectRefused, src) }
	}
	return upstream.Handlers{
		RedirectRefused: redirect,
		Elicit: func(ctx context.Context, req *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
			b.Touch()
			sink, ok := b.inflight.Single()
			if !ok {
				slog.Warn("elicitation declined: cannot attribute it to exactly one call", "server", b.name)
				return &mcp.ElicitResult{Action: "decline"}, nil
			}
			return sink(ctx, req.Params)
		},
		Progress: func(ctx context.Context, req *mcp.ProgressNotificationClientRequest) {
			b.Touch()
			if req.Params == nil || req.Params.ProgressToken == nil {
				return
			}
			if sink, ok := b.inflight.progressSink(fmt.Sprint(req.Params.ProgressToken)); ok {
				sink(ctx, req.Params)
			}
		},
		ListChanged: func(kind string) {
			b.mu.Lock()
			ls := make([]Listener, 0, len(b.listeners))
			for _, l := range b.listeners {
				if l.ListChanged != nil {
					ls = append(ls, l)
				}
			}
			b.mu.Unlock()
			for _, l := range ls {
				l.ListChanged(kind)
			}
		},
	}
}

// backoff is the delay after the n-th consecutive failure (1s, 2s, 4s ... 30s).
func backoff(n int) time.Duration {
	d := backoffBase
	for i := 1; i < n && d < backoffMax; i++ {
		d *= 2
	}
	return min(d, backoffMax)
}

func resolveErr(server string, err error) error {
	return fmt.Errorf("server %s: resolve: %w", server, err)
}

var errRetired = errors.New("backend stopped")

// ensure makes the backend run, connecting it if needed. Concurrent callers
// share one connect. stamp identifies the spec the running process was
// started from ("" disables the check).
func (b *Backend) ensure(ctx context.Context, d Def, req approval.Request, pre *spec.Resolved, stamp string) error {
	for {
		b.mu.Lock()
		switch {
		case b.retired:
			b.mu.Unlock()
			return errRetired
		case b.running && b.stamp == stamp:
			b.lastUsed = b.m.deps.Now()
			b.mu.Unlock()
			return nil
		case b.attempt != nil:
			a := b.attempt
			b.mu.Unlock()
			select {
			case <-a.done:
			case <-ctx.Done():
				return ctx.Err()
			}
			if a.err != nil && !errors.Is(a.err, context.Canceled) && !errors.Is(a.err, context.DeadlineExceeded) {
				return a.err
			}
			continue
		}
		a := &attempt{done: make(chan struct{})}
		b.attempt = a
		var old *mcp.ClientSession
		if b.running { // spec changed: replace the process
			old, b.running = b.sess, false
		}
		var wait time.Duration
		if b.failures > 0 {
			wait = b.lastFailure.Add(backoff(b.failures)).Sub(b.m.deps.Now())
		}
		b.mu.Unlock()

		if old != nil {
			_ = old.Close()
		}
		err := b.connect(ctx, d, req, pre, stamp, wait)
		b.mu.Lock()
		b.attempt = nil
		a.err = err
		b.mu.Unlock()
		close(a.done)
		return err
	}
}

func (b *Backend) connect(ctx context.Context, d Def, req approval.Request, pre *spec.Resolved, stamp string, wait time.Duration) error {
	if wait > 0 {
		select {
		case <-b.m.deps.After(wait):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	var r spec.Resolved
	if pre != nil {
		r = *pre
	} else {
		var err error
		if r, err = spec.Resolve(ctx, d.Spec, d.ProjectDir, b.m.deps.Resolver, b.m.deps.Env); err != nil {
			return resolveErr(d.Key.Server, err)
		}
	}
	cs, err := b.m.deps.Connect(ctx, d.Key.Server, r, req.Executable, b.handlers(d))
	b.mu.Lock()
	if err != nil {
		if ctx.Err() == nil { // a cancelled caller is not a backend failure
			b.failures++
			b.lastFailure = b.m.deps.Now()
		}
		b.mu.Unlock()
		return upstream.SanitizeError(d.Key.Server, r, err)
	}
	if b.retired || b.m.closed.Load() {
		b.mu.Unlock()
		_ = cs.Close()
		return errRetired
	}
	now := b.m.deps.Now()
	b.sess, b.running, b.scrub, b.stamp = cs, true, scrubOf(r), stamp
	b.connectedAt, b.lastUsed = now, now
	b.mu.Unlock()
	go b.watch(cs)
	return nil
}

// watch records a crash when the session ends without a deliberate stop, on
// the backend for its backoff and for every key using it for State.
func (b *Backend) watch(cs *mcp.ClientSession) {
	_ = cs.Wait()
	b.mu.Lock()
	if b.sess != cs || !b.running {
		b.mu.Unlock()
		return
	}
	b.running = false
	now := b.m.deps.Now()
	if now.Sub(b.connectedAt) >= stableUptime {
		b.failures = 0
	}
	b.failures++
	b.lastFailure = now
	keys := b.keysLocked()
	b.mu.Unlock()
	b.m.recordCrash(keys)
}

// keys lists the keys using the backend: holders, listeners and, for a
// private backend, its own key.
func (b *Backend) keys() []Key {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.keysLocked()
}

func (b *Backend) keysLocked() []Key {
	keys := make([]Key, 0, len(b.holders)+len(b.listeners)+1)
	if !b.shared {
		keys = append(keys, b.primary)
	}
	for k := range b.holders {
		keys = append(keys, k)
	}
	for k := range b.listeners {
		if _, dup := b.holders[k]; !dup {
			keys = append(keys, k)
		}
	}
	return keys
}

// stop closes the session deliberately: not a failure, no backoff.
func (b *Backend) stop(retire bool) {
	b.mu.Lock()
	if retire {
		b.retired = true
	}
	var s *mcp.ClientSession
	if b.running {
		s, b.running = b.sess, false
		b.failures, b.lastFailure = 0, time.Time{}
	}
	b.mu.Unlock()
	if s != nil {
		_ = s.Close()
	}
}

func (b *Backend) stopIfIdle(now time.Time, idle time.Duration) {
	b.mu.Lock()
	ok := b.running && b.attempt == nil && now.Sub(b.lastUsed) > idle && b.inflight.Count() == 0
	var s *mcp.ClientSession
	if ok {
		s, b.running = b.sess, false
		b.failures, b.lastFailure = 0, time.Time{}
	}
	b.mu.Unlock()
	if s != nil {
		_ = s.Close()
	}
}
