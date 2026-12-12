package approval

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/mahe-fi/keyhole/internal/config"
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

type flight struct {
	done chan struct{}
	err  error
}

// Gate remembers approvals in memory only.
type Gate struct {
	approver Approver
	max      int
	timeout  time.Duration

	mu       sync.Mutex
	approved map[key]Entry
	denials  map[key]int
	inflight map[key]*flight
}

func NewGate(a Approver, cfg config.ApprovalConfig, timeout time.Duration) *Gate {
	return &Gate{
		approver: a, max: cfg.MaxDenials, timeout: timeout,
		approved: map[key]Entry{}, denials: map[key]int{}, inflight: map[key]*flight{},
	}
}

// Check returns nil when the request is approved (now or earlier). Specs
// without references need no approval.
func (g *Gate) Check(ctx context.Context, r Request, specHash string) error {
	if len(r.Refs) == 0 {
		return nil
	}
	k := key{r.Profile, r.Server, specHash, r.ExecSHA256}
	g.mu.Lock()
	if _, ok := g.approved[k]; ok {
		g.mu.Unlock()
		return nil
	}
	if g.max > 0 && g.denials[k] >= g.max {
		g.mu.Unlock()
		return ErrAutoDenied
	}
	if f, ok := g.inflight[k]; ok {
		g.mu.Unlock()
		select {
		case <-f.done:
			return f.err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	f := &flight{done: make(chan struct{})}
	g.inflight[k] = f
	g.mu.Unlock()

	err := g.ask(ctx, r)

	g.mu.Lock()
	switch {
	case err == nil:
		delete(g.denials, k)
		g.approved[k] = Entry{r.Profile, r.Server, specHash, r.ExecSHA256, time.Now()}
	case errors.Is(err, ErrDenied):
		g.denials[k]++
	}
	delete(g.inflight, k)
	f.err = err
	g.mu.Unlock()
	close(f.done)
	return err
}

func (g *Gate) ask(ctx context.Context, r Request) error {
	actx, cancel := context.WithTimeout(ctx, g.timeout)
	defer cancel()
	ok, err := g.approver.Ask(actx, r)
	if actx.Err() != nil && ctx.Err() == nil {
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
}

// Pending lists requests waiting for a CLI decision; empty for other approvers.
func (g *Gate) Pending() []PendingEntry {
	if p, ok := g.approver.(interface{ Pending() []PendingEntry }); ok {
		return p.Pending()
	}
	return nil
}
