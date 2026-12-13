package approval

import (
	"context"
	"sync"
	"time"
)

// Fake is a scriptable Approver for tests. Use it by pointer.
type Fake struct {
	Answer bool
	Asked  []Request
	Delay  time.Duration // wait before answering
	Block  bool          // wait for ctx instead of answering
	Err    error         // returned instead of an answer

	mu          sync.Mutex
	active, max int
}

func (f *Fake) Ask(ctx context.Context, r Request) (bool, error) {
	f.mu.Lock()
	f.Asked = append(f.Asked, r)
	f.active++
	f.max = max(f.max, f.active)
	answer, delay, block, err := f.Answer, f.Delay, f.Block, f.Err
	f.mu.Unlock()
	defer func() { f.mu.Lock(); f.active--; f.mu.Unlock() }()
	if block {
		<-ctx.Done()
		return false, ctx.Err()
	}
	if delay > 0 {
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return false, ctx.Err()
		}
	}
	return answer && err == nil, err
}

// AskedList returns a copy of the requests asked so far.
func (f *Fake) AskedList() []Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Request(nil), f.Asked...)
}

func (f *Fake) SetAnswer(v bool) { f.mu.Lock(); f.Answer = v; f.mu.Unlock() }
func (f *Fake) SetErr(e error)   { f.mu.Lock(); f.Err = e; f.mu.Unlock() }
func (f *Fake) SetBlock(v bool)  { f.mu.Lock(); f.Block = v; f.mu.Unlock() }

// MaxActive reports the highest number of concurrent Ask calls seen.
func (f *Fake) MaxActive() int { f.mu.Lock(); defer f.mu.Unlock(); return f.max }
