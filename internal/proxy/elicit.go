package proxy

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/keyhole-mcp/keyhole/internal/backend"
)

// inputID is the key of the one input request a parked call returns.
const inputID = "e1"

var errUnknownState = errors.New("keyhole: elicitation expired or unknown")

// target names what a forwarded request addresses; a retry must match it.
type target struct{ method, name string }

// upcall sends the request upstream; tok is the upstream progress token ("" = none).
type upcall func(ctx context.Context, cs *mcp.ClientSession, tok string) (mcp.Result, error)

// request is one downstream round of a forwarded call.
type request struct {
	t         target
	state     string // RequestState of a retry, "" for a new call
	responses mcp.InputResponseMap
	session   *mcp.ServerSession
	progress  any // downstream progress token, nil = none
	canElicit bool
	up        upcall
}

// outcome is either the upstream result or error, or an input request to
// return downstream with the state that resumes the call.
type outcome struct {
	res   mcp.Result
	err   error
	input *mcp.ElicitParams
	state string
}

type callOutcome struct {
	res mcp.Result
	err error
}

type progressTarget struct {
	ss  *mcp.ServerSession
	tok any
}

// call is one upstream request that may span several downstream rounds.
type call struct {
	t        target
	elicit   chan *mcp.ElicitParams // upstream asks: the sink sends here
	reply    chan *mcp.ElicitResult // downstream answers: the sink receives here
	done     chan callOutcome       // the upstream result (buffered)
	finished chan struct{}          // closed once the call let go of the backend
	cancel   context.CancelFunc

	canElicit atomic.Bool
	prog      atomic.Pointer[progressTarget]
}

// parked is a call waiting for the downstream client to answer an elicitation.
type parked struct {
	c        *call
	deadline time.Time
	timer    *time.Timer
}

// forward runs one downstream round of a call.
func (e *Endpoint) forward(ctx context.Context, r request) outcome {
	if r.state != "" {
		return e.resume(ctx, r)
	}
	c, err := e.start(ctx, r)
	if err != nil {
		return outcome{err: err}
	}
	return e.wait(ctx, c)
}

// start acquires the backend and sends the request upstream on a context
// that outlives the downstream request (the call may be parked) and ends
// with the call, its expiry or Close.
func (e *Endpoint) start(ctx context.Context, r request) (*call, error) {
	b, err := e.acquire(ctx)
	if err != nil {
		return nil, err
	}
	callCtx, cancel := context.WithCancel(e.ctx)
	c := &call{
		t: r.t, elicit: make(chan *mcp.ElicitParams), reply: make(chan *mcp.ElicitResult),
		done: make(chan callOutcome, 1), finished: make(chan struct{}), cancel: cancel,
	}
	c.setDownstream(r)
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		cancel()
		e.m.Release(e.d.Key)
		return nil, errClosed
	}
	e.calls[c] = struct{}{}
	e.wg.Add(1)
	e.mu.Unlock()

	id := randomID()
	inf := b.InFlight()
	inf.Begin(id, c.sink(callCtx, b))
	tok := ""
	if r.progress != nil {
		tok = randomID()
		inf.RegisterProgress(tok, c.relayProgress)
	}
	if e.afterBegin != nil {
		e.afterBegin()
	}
	go func() {
		defer e.wg.Done()
		res, err := r.up(callCtx, b.Session(), tok)
		if e.beforeEnd != nil {
			e.beforeEnd()
		}
		inf.End(id)
		if tok != "" {
			inf.UnregisterProgress(tok)
		}
		e.m.Release(e.d.Key)
		cancel()
		e.mu.Lock()
		delete(e.calls, c)
		e.mu.Unlock()
		c.done <- callOutcome{res: res, err: b.Err(err)}
		close(c.finished)
	}()
	return c, nil
}

// wait returns the call's result, or parks it on its next elicitation.
// Cancelling ctx cancels the upstream call.
func (e *Endpoint) wait(ctx context.Context, c *call) outcome {
	select {
	case o := <-c.done:
		return outcome{res: o.res, err: o.err}
	case p := <-c.elicit:
		id, err := e.park(c)
		if err != nil {
			c.cancel()
			return outcome{err: err}
		}
		track(ctx, id)
		return outcome{input: p, state: id}
	case <-ctx.Done():
		c.cancel()
		return outcome{err: ctx.Err()}
	}
}

// resume continues a parked call with the downstream answer.
func (e *Endpoint) resume(ctx context.Context, r request) outcome {
	e.mu.Lock()
	p, ok := e.parked[r.state]
	if ok && p.c.t == r.t {
		delete(e.parked, r.state) // single use: the next round gets a new state
	} else {
		ok = false
	}
	e.mu.Unlock()
	if !ok {
		return outcome{err: errUnknownState}
	}
	p.timer.Stop()
	c := p.c
	if e.now().After(p.deadline) {
		c.cancel()
		<-c.finished
		return outcome{err: errUnknownState}
	}
	c.setDownstream(r)
	ans, _ := r.responses[inputID].(*mcp.ElicitResult)
	if ans == nil {
		ans = &mcp.ElicitResult{Action: "cancel"}
	}
	select {
	case c.reply <- ans:
	case o := <-c.done:
		return outcome{res: o.res, err: o.err}
	case <-ctx.Done():
		c.cancel()
		return outcome{err: ctx.Err()}
	}
	return e.wait(ctx, c)
}

func (e *Endpoint) park(c *call) (string, error) {
	id := randomID()
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return "", errClosed
	}
	e.parked[id] = &parked{c: c, deadline: e.now().Add(e.ttl), timer: time.AfterFunc(e.ttl, func() { e.expire(id) })}
	return id, nil
}

// expire cancels the parked call id, if it is still parked.
func (e *Endpoint) expire(id string) {
	e.mu.Lock()
	p, ok := e.parked[id]
	delete(e.parked, id)
	e.mu.Unlock()
	if ok {
		p.timer.Stop()
		p.c.cancel()
	}
}

// abort cancels calls parked by a downstream request that then failed.
func (e *Endpoint) abort(ids []string) {
	for _, id := range ids {
		e.expire(id)
	}
}

// setDownstream points elicitation and progress at the current round.
func (c *call) setDownstream(r request) {
	c.canElicit.Store(r.canElicit)
	if r.progress != nil && r.session != nil {
		c.prog.Store(&progressTarget{ss: r.session, tok: r.progress})
	} else {
		c.prog.Store(nil)
	}
}

// sink hands an upstream elicitation to the waiting downstream round and
// blocks for the answer.
func (c *call) sink(callCtx context.Context, b *backend.Backend) backend.ElicitSink {
	return func(ctx context.Context, p *mcp.ElicitParams) (*mcp.ElicitResult, error) {
		if !c.canElicit.Load() {
			slog.Warn("elicitation declined: the client does not support elicitation", "server", b.String())
			return &mcp.ElicitResult{Action: "decline"}, nil
		}
		select {
		case c.elicit <- p:
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-callCtx.Done():
			return nil, callCtx.Err()
		}
		select {
		case r := <-c.reply:
			return r, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-callCtx.Done():
			return nil, callCtx.Err()
		}
	}
}

func (c *call) relayProgress(ctx context.Context, p *mcp.ProgressNotificationParams) {
	t := c.prog.Load()
	if t == nil {
		return
	}
	_ = t.ss.NotifyProgress(ctx, &mcp.ProgressNotificationParams{
		ProgressToken: t.tok, Progress: p.Progress, Total: p.Total, Message: p.Message,
	})
}

// randomID returns 128 random bits, hex encoded.
func randomID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// tracker records the calls parked while serving one downstream request.
type tracker struct {
	mu     sync.Mutex
	parked []string
}

type trackerKey struct{}

func withTracker(ctx context.Context, t *tracker) context.Context {
	return context.WithValue(ctx, trackerKey{}, t)
}

func track(ctx context.Context, id string) {
	if t, ok := ctx.Value(trackerKey{}).(*tracker); ok {
		t.mu.Lock()
		t.parked = append(t.parked, id)
		t.mu.Unlock()
	}
}

func (t *tracker) ids() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]string(nil), t.parked...)
}
