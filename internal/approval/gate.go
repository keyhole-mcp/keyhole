package approval

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/keyhole-mcp/keyhole/internal/config"
)

var (
	// ErrDenied means the user explicitly denied the request.
	ErrDenied = errors.New("approval denied")
	// ErrAutoDenied means the same request was denied too often and is no longer asked.
	ErrAutoDenied = errors.New("approval auto-denied after repeated denials")
	// ErrNoGUI means no dialog could be shown.
	ErrNoGUI = errors.New("no GUI available for approval")
)

// Approver asks a human whether a request may proceed.
type Approver interface {
	Ask(ctx context.Context, r Request) (bool, error)
}

// Entry is a remembered approval.
type Entry struct {
	Profile, Server, SpecHash, ExecSHA256 string
	ApprovedAt                            time.Time
}

type key struct{ profile, server, specHash, execSHA string }

type pair struct{ profile, server string }

type flight struct {
	done chan struct{}
	err  error
}

// Gate remembers approvals in memory only.
type Gate struct {
	approver Approver
	max      int
	timeout  time.Duration
	dialog   chan struct{} // one dialog at a time

	beforeRecord func() // test hook, runs before an outcome is recorded

	mu          sync.Mutex
	approved    map[key]Entry
	denials     map[key]int
	pairDenials map[pair]int
	inflight    map[key]*flight
	lastErr     map[key]error // last outcome that was neither an answer nor a limit (no GUI, timeout)
}

func NewGate(a Approver, cfg config.ApprovalConfig, timeout time.Duration) *Gate {
	return &Gate{
		approver: a, max: cfg.MaxDenials, timeout: timeout, dialog: make(chan struct{}, 1),
		approved: map[key]Entry{}, denials: map[key]int{}, pairDenials: map[pair]int{}, inflight: map[key]*flight{},
		lastErr: map[key]error{},
	}
}

// Check returns nil when the request is approved (now or earlier). Only
// remote servers without references need no approval; every local process
// is asked, with or without references.
func (g *Gate) Check(ctx context.Context, r Request) error {
	if !r.NeedsApproval() {
		return nil
	}
	k := key{r.Profile, r.Server, r.SpecHash, r.ExecSHA256}
	p := pair{r.Profile, r.Server}
	g.mu.Lock()
	if _, ok := g.approved[k]; ok {
		g.mu.Unlock()
		return nil
	}
	if g.max > 0 && (g.denials[k] >= g.max || g.pairDenials[p] >= g.max) {
		g.mu.Unlock()
		return ErrAutoDenied
	}
	f, ok := g.inflight[k]
	if !ok {
		f = &flight{done: make(chan struct{})}
		g.inflight[k] = f
		go g.run(k, p, f, r)
	}
	g.mu.Unlock()
	select {
	case <-f.done:
		return f.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// run asks once for a key. It is independent of any caller's context so that
// one waiter giving up does not abort the dialog for the others.
func (g *Gate) run(k key, p pair, f *flight, r Request) {
	var err error
	g.dialog <- struct{}{} // queue; each dialog is bounded by the timeout
	defer func() {
		if rec := recover(); rec != nil {
			err = errors.New("approver panicked")
		}
		if g.beforeRecord != nil {
			g.beforeRecord()
		}
		g.mu.Lock()
		switch {
		case err == nil:
			delete(g.denials, k)
			delete(g.lastErr, k)
			g.approved[k] = Entry{r.Profile, r.Server, r.SpecHash, r.ExecSHA256, time.Now()}
		case errors.Is(err, ErrDenied):
			delete(g.lastErr, k)
			g.denials[k]++
			g.pairDenials[p]++
		case !errors.Is(err, ErrAutoDenied):
			g.lastErr[k] = err
		}
		delete(g.inflight, k)
		f.err = err
		g.mu.Unlock()
		<-g.dialog // released only after the outcome is recorded
		close(f.done)
	}()
	err = g.ask(k, p, r)
}

// ask runs with the dialog slot held; run releases it after recording the outcome.
func (g *Gate) ask(k key, p pair, r Request) error {
	g.mu.Lock()
	limited := g.max > 0 && (g.denials[k] >= g.max || g.pairDenials[p] >= g.max)
	g.mu.Unlock()
	if limited {
		return ErrAutoDenied
	}
	ctx, cancel := context.WithTimeout(context.Background(), g.timeout)
	defer cancel()
	ok, err := g.approver.Ask(ctx, r)
	if ctx.Err() != nil {
		return fmt.Errorf("approval timed out after %s: %w", g.timeout, context.DeadlineExceeded)
	}
	if err != nil {
		return err
	}
	if !ok {
		return ErrDenied
	}
	return nil
}

// GateState is what the gate knows about one request (profile, server, spec
// hash and executable hash).
type GateState struct {
	Approved    bool // remembered approval
	InFlight    bool // a dialog or CLI-queue entry is waiting for an answer
	AutoDenied  bool // not approved and denied too often: Check fails without asking
	Denials     int  // denials of this exact request
	PairDenials int  // denials of any variant of this profile and server
	MaxDenials  int  // approval.max_denials; 0 means no limit

	// The last attempt to ask ended without an answer; cleared by an answer.
	LastError string // its message
	NoGUI     bool   // no dialog could be shown (ErrNoGUI)
	TimedOut  bool   // nobody answered within the approval timeout
}

// State reports the gate's state for r without asking or changing anything.
func (g *Gate) State(r Request) GateState {
	k := key{r.Profile, r.Server, r.SpecHash, r.ExecSHA256}
	p := pair{r.Profile, r.Server}
	g.mu.Lock()
	defer g.mu.Unlock()
	_, approved := g.approved[k]
	_, inflight := g.inflight[k]
	st := GateState{
		Approved: approved, InFlight: inflight, Denials: g.denials[k], PairDenials: g.pairDenials[p], MaxDenials: g.max,
		AutoDenied: !approved && g.max > 0 && (g.denials[k] >= g.max || g.pairDenials[p] >= g.max),
	}
	if err := g.lastErr[k]; err != nil {
		st.LastError = err.Error()
		st.NoGUI = errors.Is(err, ErrNoGUI)
		st.TimedOut = errors.Is(err, context.DeadlineExceeded)
	}
	return st
}

// List returns remembered approvals, ordered by profile, server, time.
func (g *Gate) List() []Entry {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make([]Entry, 0, len(g.approved))
	for _, e := range g.approved {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Profile != b.Profile {
			return a.Profile < b.Profile
		}
		if a.Server != b.Server {
			return a.Server < b.Server
		}
		return a.ApprovedAt.Before(b.ApprovedAt)
	})
	return out
}

// Revoke forgets all approvals and denial counters for the profile/server pair.
func (g *Gate) Revoke(profile, server string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for k := range g.approved {
		if k.profile == profile && k.server == server {
			delete(g.approved, k)
		}
	}
	for k := range g.denials {
		if k.profile == profile && k.server == server {
			delete(g.denials, k)
		}
	}
	delete(g.pairDenials, pair{profile, server})
	for k := range g.lastErr {
		if k.profile == profile && k.server == server {
			delete(g.lastErr, k)
		}
	}
}

// Pending lists requests waiting for a CLI decision; empty for other approvers.
func (g *Gate) Pending() []PendingEntry {
	if p, ok := g.approver.(interface{ Pending() []PendingEntry }); ok {
		return p.Pending()
	}
	return nil
}
