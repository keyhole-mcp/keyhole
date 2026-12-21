package secrets

import (
	"context"
	"fmt"
	"maps"
	"sort"
	"sync"
	"time"

	"github.com/keyhole-mcp/keyhole/internal/subst"
)

type entry struct {
	val     Value
	set     map[string]Value
	expires time.Time
}

// Resolver resolves references through providers with a TTL cache. It is safe
// for concurrent use.
type Resolver struct {
	providers map[string]Provider
	ttl       time.Duration
	now       func() time.Time

	mu    sync.Mutex
	cache map[string]entry
}

// NewResolver builds a Resolver over providers. now is injectable for tests.
func NewResolver(providers []Provider, ttl time.Duration, now func() time.Time) *Resolver {
	m := make(map[string]Provider, len(providers))
	for _, p := range providers {
		m[p.Scheme()] = p
	}
	if now == nil {
		now = time.Now
	}
	return &Resolver{providers: m, ttl: ttl, now: now, cache: map[string]entry{}}
}

// Schemes lists the schemes with a configured provider, sorted.
func (r *Resolver) Schemes() []string {
	out := make([]string, 0, len(r.providers))
	for s := range r.providers {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

// Flush drops all cached values and calls Flush on every provider that
// implements Flusher.
func (r *Resolver) Flush() {
	r.mu.Lock()
	clear(r.cache)
	r.mu.Unlock()
	for _, p := range r.providers {
		if f, ok := p.(Flusher); ok {
			f.Flush()
		}
	}
}

func (r *Resolver) lookup(key string) (entry, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.cache[key]
	if ok && !r.now().Before(e.expires) {
		delete(r.cache, key)
		return entry{}, false
	}
	return e, ok
}

func (r *Resolver) store(key string, e entry) {
	e.expires = r.now().Add(r.ttl)
	r.mu.Lock()
	r.cache[key] = e
	r.mu.Unlock()
}

// Resolve returns the secret for ref, using the cache within the TTL.
func (r *Resolver) Resolve(ctx context.Context, ref subst.Ref) (Value, error) {
	p, ok := r.providers[ref.Scheme]
	if !ok {
		return Value{}, fmt.Errorf("resolve %s: no provider for scheme %q", ref, ref.Scheme)
	}
	key := ref.Scheme + "\x00" + ref.Path
	if e, ok := r.lookup(key); ok {
		return e.val, nil
	}
	v, err := p.Resolve(ctx, ref.Path)
	if err != nil {
		return Value{}, fmt.Errorf("resolve %s: %w", ref, err)
	}
	r.store(key, entry{val: v})
	return v, nil
}

// ResolveSet returns the named secret set from the scheme's provider, which
// must implement SetProvider.
func (r *Resolver) ResolveSet(ctx context.Context, scheme, ref string) (map[string]Value, error) {
	disp := scheme + ":" + ref
	p, ok := r.providers[scheme]
	if !ok {
		return nil, fmt.Errorf("resolve set %s: no provider for scheme %q", disp, scheme)
	}
	sp, ok := p.(SetProvider)
	if !ok {
		return nil, fmt.Errorf("resolve set %s: provider %q does not support sets", disp, scheme)
	}
	key := "set\x00" + scheme + "\x00" + ref
	if e, ok := r.lookup(key); ok {
		return maps.Clone(e.set), nil
	}
	m, err := sp.ResolveSet(ctx, ref)
	if err != nil {
		return nil, fmt.Errorf("resolve set %s: %w", disp, err)
	}
	r.store(key, entry{set: maps.Clone(m)})
	return m, nil
}
