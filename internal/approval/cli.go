package approval

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"
)

// PendingEntry is a request waiting for a CLI decision.
type PendingEntry struct {
	ID      string
	Request Request
	Since   time.Time
}

// CLIQueue is the headless Approver: requests wait until Approve or Deny.
type CLIQueue struct {
	mu      sync.Mutex
	pending map[string]*queued
}

type queued struct {
	entry  PendingEntry
	answer chan bool // buffered 1
}

func NewCLIQueue() *CLIQueue { return &CLIQueue{pending: map[string]*queued{}} }

func (q *CLIQueue) Ask(ctx context.Context, r Request) (bool, error) {
	var raw [4]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return false, err
	}
	id := hex.EncodeToString(raw[:])
	item := &queued{entry: PendingEntry{ID: id, Request: r, Since: time.Now()}, answer: make(chan bool, 1)}
	q.mu.Lock()
	q.pending[id] = item
	q.mu.Unlock()
	defer func() {
		q.mu.Lock()
		delete(q.pending, id)
		q.mu.Unlock()
	}()
	select {
	case ok := <-item.answer:
		return ok, nil
	case <-ctx.Done():
		return false, ctx.Err()
	}
}

func (q *CLIQueue) Approve(id string) error { return q.resolve(id, true) }
func (q *CLIQueue) Deny(id string) error    { return q.resolve(id, false) }

func (q *CLIQueue) resolve(id string, ok bool) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	item, found := q.pending[id]
	if !found {
		return fmt.Errorf("no pending approval %q", id)
	}
	select {
	case item.answer <- ok:
	default:
		return errors.New("approval already decided")
	}
	return nil
}

// Pending lists waiting requests, oldest first.
func (q *CLIQueue) Pending() []PendingEntry {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := make([]PendingEntry, 0, len(q.pending))
	for _, it := range q.pending {
		out = append(out, it.entry)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Since.Before(out[j].Since) })
	return out
}
