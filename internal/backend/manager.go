// Package backend owns the upstream MCP backends: lazy start after approval,
// per-profile isolation with opt-in sharing, call attribution, idle stop and
// crash restart with backoff.
package backend

import (
	"context"
	"errors"
	"log/slog"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/keyhole-mcp/keyhole/internal/approval"
	"github.com/keyhole-mcp/keyhole/internal/config"
	"github.com/keyhole-mcp/keyhole/internal/events"
	"github.com/keyhole-mcp/keyhole/internal/secrets"
	"github.com/keyhole-mcp/keyhole/internal/spec"
	"github.com/keyhole-mcp/keyhole/internal/upstream"
)

const sweepInterval = 30 * time.Second

// failLogWindow suppresses repeats of one start failure (same profile,
// server and message) in the log.
const failLogWindow = 30 * time.Second

// Def describes one server of one profile.
type Def struct {
	Key        Key
	ProjectDir string
	Spec       spec.Server
}

// Deps are the manager's collaborators. Connect, Now, After and Log default
// to upstream.Connect, time.Now, time.After and slog.Default().
type Deps struct {
	Resolver *secrets.Resolver
	Gate     *approval.Gate
	Env      config.EnvConfig
	Connect  func(ctx context.Context, name string, r spec.Resolved, exe string, h upstream.Handlers) (*mcp.ClientSession, error)
	Now      func() time.Time
	After    func(time.Duration) <-chan time.Time
	Log      *slog.Logger
	// Report, if not nil, receives security events: a start refused because
	// the server was auto-denied, and a refused cross-origin redirect.
	Report events.ReportFunc
}

// Stat describes one holder of a backend.
type Stat struct {
	Key      Key
	Shared   bool
	Refs     int
	Running  bool
	LastUsed time.Time
}

// ErrClosed is returned by Acquire after Close.
var ErrClosed = errors.New("backend manager closed")

// Manager owns all backends. Lock order: Manager.mu, then Backend.mu.
type Manager struct {
	deps Deps
	idle time.Duration

	afterSlot func() // test hook

	closed atomic.Bool
	done   chan struct{}
	wg     sync.WaitGroup

	mu       sync.Mutex
	slots    map[string]*Backend // by isolation id
	byKey    map[Key]*Backend    // holders' current backend
	lastSlot map[Key]*Backend    // the slot each key last used, for State

	failMu    sync.Mutex
	fails     map[Key]Failure // last failure per key with no later success
	epochs    map[Key]uint64  // per key, dropped by a stop: a start begun before it records no failure
	nextEpoch uint64

	logMu  sync.Mutex
	logged map[string]time.Time // start failures logged, by profile, server and message
}

// NewManager creates a manager that stops backends unused for idle.
func NewManager(deps Deps, idle time.Duration) *Manager {
	if deps.Connect == nil {
		deps.Connect = upstream.Connect
	}
	if deps.Now == nil {
		deps.Now = time.Now
	}
	if deps.After == nil {
		deps.After = time.After
	}
	if deps.Log == nil {
		deps.Log = slog.Default()
	}
	m := &Manager{deps: deps, idle: idle, done: make(chan struct{}),
		slots: map[string]*Backend{}, byKey: map[Key]*Backend{}, lastSlot: map[Key]*Backend{},
		fails: map[Key]Failure{}, epochs: map[Key]uint64{}, logged: map[string]time.Time{}}
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		t := time.NewTicker(sweepInterval)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				m.sweep()
			case <-m.done:
				return
			}
		}
	}()
	return m
}

// Acquire returns the running backend for d, after approval, secret
// resolution and (when needed) connecting. Approval is checked on every call,
// per profile. Backends of specs with Shared set are keyed by their resolved
// content and shared across profiles; others are private to d.Key. Pair each
// successful Acquire with Release. A failure is also logged as a warning
// (server, profile, err), at most once per failLogWindow for the same
// message; a cancelled caller or a closed manager is not logged.
//
// A failure that is not the gate's (secret resolution, connect, a missing
// command) is remembered for State until the key's next successful Acquire,
// unless a stop of the key came while it was starting.
func (m *Manager) Acquire(ctx context.Context, d Def, l Listener) (*Backend, error) {
	epoch := m.epoch(d.Key)
	b, err := m.acquire(ctx, d, l)
	var ge gateError
	gated := errors.As(err, &ge)
	if gated {
		err = ge.err
	}
	switch {
	case err == nil:
		// The backend runs: forget this key's failure, and a crash recorded
		// on any other key sharing it.
		others := b.keys()
		m.failMu.Lock()
		delete(m.fails, d.Key)
		for _, k := range others {
			if m.fails[k].Crash {
				delete(m.fails, k)
			}
		}
		m.failMu.Unlock()
	case ctx.Err() == nil && !errors.Is(err, ErrClosed):
		if gated && errors.Is(err, approval.ErrAutoDenied) && m.deps.Report != nil {
			// Not the user's own denial: something still starts a server
			// the user denied repeatedly. keyhole apply does not come here.
			m.deps.Report(events.AutoDenied, events.Source{Profile: d.Key.Profile, Server: d.Key.Server, Project: d.ProjectDir})
		}
		m.logStartFailure(d.Key, err)
		if !gated {
			m.recordFailure(err.Error(), d.Key, epoch)
		}
	}
	return b, err
}

// gateError marks an error from the approval gate inside acquire: an approval
// state, not a backend failure.
type gateError struct{ err error }

func (e gateError) Error() string { return e.err.Error() }
func (e gateError) Unwrap() error { return e.err }

// Failure is a server's last failure: a start that failed or a crash.
type Failure struct {
	Message string // sanitized: reference and variable names, never values
	At      time.Time
	Crash   bool // the running backend exited, as opposed to a failed start
}

// ServerState is what the manager knows about one key.
type ServerState struct {
	Running, Shared bool // of the slot the key last used (the shared slot for a shared server)
	LastUsed        time.Time
	Failure         *Failure      // last failure with no later success
	Backoff         time.Duration // how long the next Acquire waits before connecting; 0 if not at all
}

// epoch returns k's current epoch, starting one if a stop dropped it.
func (m *Manager) epoch(k Key) uint64 {
	m.failMu.Lock()
	defer m.failMu.Unlock()
	e, ok := m.epochs[k]
	if !ok {
		m.nextEpoch++
		e = m.nextEpoch
		m.epochs[k] = e
	}
	return e
}

// recordFailure records a failed start begun in epoch, unless a stop of k
// came since: the stop cleared k's state, and the start's spec may be gone.
func (m *Manager) recordFailure(msg string, k Key, epoch uint64) {
	now := m.deps.Now()
	m.failMu.Lock()
	if m.epochs[k] == epoch {
		m.fails[k] = Failure{Message: msg, At: now}
	}
	m.failMu.Unlock()
}

// recordCrash records a crash on every key using the backend, each under its
// own server name (a shared backend serves different names).
func (m *Manager) recordCrash(keys []Key) {
	now := m.deps.Now()
	m.failMu.Lock()
	for _, k := range keys {
		m.fails[k] = Failure{Message: "server " + k.Server + " exited unexpectedly", At: now, Crash: true}
	}
	m.failMu.Unlock()
}

// State reports k's backend state without starting or changing anything.
func (m *Manager) State(k Key) ServerState {
	var st ServerState
	m.mu.Lock()
	b := m.lastSlot[k]
	m.mu.Unlock()
	if b != nil {
		now := m.deps.Now()
		b.mu.Lock()
		st.Running, st.Shared, st.LastUsed = b.running, b.shared, b.lastUsed
		if !b.running && b.failures > 0 {
			st.Backoff = max(b.lastFailure.Add(backoff(b.failures)).Sub(now), 0)
		}
		b.mu.Unlock()
	}
	m.failMu.Lock()
	if f, ok := m.fails[k]; ok {
		st.Failure = &f
	}
	m.failMu.Unlock()
	return st
}

// logStartFailure logs err unless the same failure of k was logged within
// failLogWindow. The errors carry reference and variable names, never
// values, and upstream errors are already sanitized.
func (m *Manager) logStartFailure(k Key, err error) {
	msg := err.Error()
	id := k.Profile + "\x00" + k.Server + "\x00" + msg
	now := m.deps.Now()
	m.logMu.Lock()
	for key, at := range m.logged {
		if now.Sub(at) >= failLogWindow {
			delete(m.logged, key)
		}
	}
	_, seen := m.logged[id]
	if !seen {
		m.logged[id] = now
	}
	m.logMu.Unlock()
	if !seen {
		m.deps.Log.Warn("backend start failed", "server", k.Server, "profile", k.Profile, "err", msg)
	}
}

func (m *Manager) acquire(ctx context.Context, d Def, l Listener) (*Backend, error) {
	if m.closed.Load() {
		return nil, ErrClosed
	}
	req, err := approval.NewRequest(d.Key.Profile, d.ProjectDir, d.Key.Server, d.Spec)
	if err != nil {
		return nil, err
	}
	if err := m.deps.Gate.Check(ctx, req); err != nil {
		return nil, gateError{err}
	}
	id, stamp := "k\x00"+d.Key.Profile+"\x00"+d.Key.Server, req.SpecHash+"|"+req.ExecSHA256
	var pre *spec.Resolved
	if d.Spec.Shared {
		r, err := spec.Resolve(ctx, d.Spec, d.ProjectDir, m.deps.Resolver, m.deps.Env)
		if err != nil {
			return nil, resolveErr(d.Key.Server, err)
		}
		pre, id, stamp = &r, "s\x00"+r.SharedKey()+"\x00"+req.ExecSHA256, ""
	}
	for retry := false; ; retry = true {
		// A retry means the slot was stopped under us, possibly by a
		// revoke; ask the gate again before using a fresh slot.
		if retry {
			if err := m.deps.Gate.Check(ctx, req); err != nil {
				return nil, gateError{err}
			}
		}
		b, err := m.slot(id, d)
		if err != nil {
			return nil, err
		}
		if m.afterSlot != nil {
			m.afterSlot()
		}
		if err := b.ensure(ctx, d, req, pre, stamp); err != nil {
			if errors.Is(err, errRetired) {
				if m.closed.Load() {
					return nil, ErrClosed
				}
				continue // slot was stopped under us; use a fresh one
			}
			return nil, err
		}
		if m.register(b, d.Key, l) {
			return b, nil
		}
	}
}

func (m *Manager) slot(id string, d Def) (*Backend, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed.Load() {
		return nil, ErrClosed
	}
	b := m.slots[id]
	if b == nil {
		b = &Backend{name: d.Key.Server, primary: d.Key, shared: d.Spec.Shared, m: m,
			holders: map[Key]int{}, listeners: map[Key]Listener{}}
		m.slots[id] = b
	}
	m.lastSlot[d.Key] = b
	return b, nil
}

// register adds a holder; false when b was retired meanwhile.
func (m *Manager) register(b *Backend, k Key, l Listener) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if prev := m.byKey[k]; prev != nil && prev != b {
		prev.mu.Lock()
		delete(prev.holders, k)
		delete(prev.listeners, k)
		prev.mu.Unlock()
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.retired {
		return false
	}
	b.holders[k]++
	b.listeners[k] = l
	b.lastUsed = m.deps.Now()
	m.byKey[k] = b
	return true
}

// Release drops one reference taken by Acquire. It does not stop the backend;
// that happens when it has been idle long enough.
func (m *Manager) Release(k Key) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b := m.byKey[k]
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.holders[k]--; b.holders[k] <= 0 {
		delete(b.holders, k)
		delete(m.byKey, k) // the listener stays: notifications arrive between requests
	}
}

// StopProfile stops the profile's private backends and drops its references
// to shared ones, stopping a shared backend once no profile holds it.
func (m *Manager) StopProfile(profile string) {
	m.stopWhere(func(k Key) bool { return k.Profile == profile })
}

// StopServer is StopProfile for one server of a profile.
func (m *Manager) StopServer(k Key) {
	m.stopWhere(func(x Key) bool { return x == k })
}

func (m *Manager) stopWhere(match func(Key) bool) {
	var stop []*Backend
	m.mu.Lock()
	for k := range m.byKey {
		if match(k) {
			delete(m.byKey, k)
		}
	}
	for k := range m.lastSlot {
		if match(k) {
			delete(m.lastSlot, k)
		}
	}
	m.failMu.Lock()
	for k := range m.fails {
		if match(k) {
			delete(m.fails, k)
		}
	}
	for k := range m.epochs {
		if match(k) {
			delete(m.epochs, k)
		}
	}
	m.failMu.Unlock()
	for id, b := range m.slots {
		b.mu.Lock()
		removed := false
		for k := range b.holders {
			if match(k) {
				delete(b.holders, k)
				removed = true
			}
		}
		for k := range b.listeners {
			if match(k) {
				delete(b.listeners, k)
				removed = true
			}
		}
		if (!b.shared && match(b.primary)) || (b.shared && removed && len(b.holders) == 0) {
			delete(m.slots, id)
			stop = append(stop, b)
		}
		b.mu.Unlock()
	}
	m.mu.Unlock()
	for _, b := range stop {
		b.stop(true)
	}
}

// Stats lists every held or running backend, one entry per holder.
func (m *Manager) Stats() []Stat {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Stat
	for _, b := range m.slots {
		b.mu.Lock()
		for k, n := range b.holders {
			out = append(out, Stat{Key: k, Shared: b.shared, Refs: n, Running: b.running, LastUsed: b.lastUsed})
		}
		if len(b.holders) == 0 && b.running {
			out = append(out, Stat{Key: b.primary, Shared: b.shared, Running: true, LastUsed: b.lastUsed})
		}
		b.mu.Unlock()
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Key.Profile != out[j].Key.Profile {
			return out[i].Key.Profile < out[j].Key.Profile
		}
		return out[i].Key.Server < out[j].Key.Server
	})
	return out
}

// sweep stops idle backends and forgets stale unheld slots.
func (m *Manager) sweep() {
	now := m.deps.Now()
	m.mu.Lock()
	bs := make([]*Backend, 0, len(m.slots))
	for _, b := range m.slots {
		bs = append(bs, b)
	}
	m.mu.Unlock()
	for _, b := range bs {
		b.stopIfIdle(now, m.idle)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, b := range m.slots {
		b.mu.Lock()
		if len(b.holders) == 0 && !b.running && b.attempt == nil && now.Sub(b.lastFailure) > backoffMax {
			b.retired = true // an Acquire still holding it retries on a fresh slot
			delete(m.slots, id)
		}
		b.mu.Unlock()
	}
}

// closeTimeout bounds how long Close waits for backends to stop, so that
// shutdown fits a service manager's stop timeout.
var closeTimeout = 30 * time.Second

// Close stops the sweeper and every backend, in parallel, waiting at most
// closeTimeout; later Acquires fail.
func (m *Manager) Close() {
	if !m.closed.CompareAndSwap(false, true) {
		return
	}
	close(m.done)
	m.wg.Wait()
	m.mu.Lock()
	bs := make([]*Backend, 0, len(m.slots))
	for _, b := range m.slots {
		bs = append(bs, b)
	}
	m.slots, m.byKey = map[string]*Backend{}, map[Key]*Backend{}
	m.mu.Unlock()
	var wg sync.WaitGroup
	for _, b := range bs {
		wg.Go(func() { b.stop(true) })
	}
	stopped := make(chan struct{})
	go func() { wg.Wait(); close(stopped) }()
	t := time.NewTimer(closeTimeout)
	defer t.Stop()
	select {
	case <-stopped:
	case <-t.C:
		slog.Warn("backends still stopping at shutdown timeout", "timeout", closeTimeout)
	}
}
