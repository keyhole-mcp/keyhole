package backend

import (
	"context"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ElicitSink answers an elicitation raised by the backend during a call.
type ElicitSink func(ctx context.Context, p *mcp.ElicitParams) (*mcp.ElicitResult, error)

// ProgressSink receives progress notifications for one progress token.
type ProgressSink func(ctx context.Context, p *mcp.ProgressNotificationParams)

// InFlight tracks the calls running on one backend so server-initiated
// requests can be attributed to a client. The zero value is ready to use.
type InFlight struct {
	mu       sync.Mutex
	calls    map[string]ElicitSink
	progress map[string]ProgressSink
}

// Begin records a running call and the sink for its elicitations.
func (f *InFlight) Begin(callID string, sink ElicitSink) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.calls == nil {
		f.calls = map[string]ElicitSink{}
	}
	f.calls[callID] = sink
}

// End removes a finished call.
func (f *InFlight) End(callID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.calls, callID)
}

// Single returns the sink of the only running call. It reports false when no
// call or more than one call is running, because an elicitation cannot then
// be attributed.
func (f *InFlight) Single() (ElicitSink, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) != 1 {
		return nil, false
	}
	for _, s := range f.calls {
		return s, s != nil
	}
	return nil, false
}

// Count returns the number of running calls.
func (f *InFlight) Count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

// RegisterProgress routes progress notifications carrying token to sink.
func (f *InFlight) RegisterProgress(token string, sink ProgressSink) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.progress == nil {
		f.progress = map[string]ProgressSink{}
	}
	f.progress[token] = sink
}

// UnregisterProgress removes the route for token.
func (f *InFlight) UnregisterProgress(token string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.progress, token)
}

func (f *InFlight) progressSink(token string) (ProgressSink, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.progress[token]
	return s, ok
}
