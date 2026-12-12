package secrets

import (
	"context"
	"fmt"
	"sync"
)

// Fake is an in-memory provider for tests. SchemeName defaults to "fake".
type Fake struct {
	SchemeName string
	Values     map[string]string
	Sets       map[string]map[string]string
	Calls      int

	mu sync.Mutex
}

// Scheme returns SchemeName, or "fake" when unset.
func (f *Fake) Scheme() string {
	if f.SchemeName == "" {
		return "fake"
	}
	return f.SchemeName
}

// Resolve looks up path in Values.
func (f *Fake) Resolve(_ context.Context, path string) (Value, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Calls++
	s, ok := f.Values[path]
	if !ok {
		return Value{}, fmt.Errorf("%q: %w", path, ErrNotFound)
	}
	return NewValue(s), nil
}

// ResolveSet looks up ref in Sets.
func (f *Fake) ResolveSet(_ context.Context, ref string) (map[string]Value, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Calls++
	set, ok := f.Sets[ref]
	if !ok {
		return nil, fmt.Errorf("%q: %w", ref, ErrNotFound)
	}
	out := make(map[string]Value, len(set))
	for k, v := range set {
		out[k] = NewValue(v)
	}
	return out, nil
}

// CallCount returns Calls under the lock. Prefer it to reading Calls directly
// whenever other goroutines may still be resolving.
func (f *Fake) CallCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.Calls
}
