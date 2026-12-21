package secrets

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/keyhole-mcp/keyhole/internal/config"
)

// ErrNotFound reports that a provider has no secret for the reference.
var ErrNotFound = errors.New("secret not found")

// Provider resolves single secrets for one reference scheme.
type Provider interface {
	Scheme() string
	Resolve(ctx context.Context, path string) (Value, error)
}

// SetProvider resolves a named set of secrets (for example envFrom).
type SetProvider interface {
	ResolveSet(ctx context.Context, ref string) (map[string]Value, error)
}

// Flusher is implemented by providers that keep state Resolver.Flush should
// drop (for example a remembered authorization denial).
type Flusher interface {
	Flush()
}

// Factory builds a provider from config. It returns (nil, nil) when the
// provider is disabled by cfg.
type Factory func(cfg config.Config) (Provider, error)

type registry struct {
	mu        sync.Mutex
	factories map[string]Factory
}

func newRegistry() *registry { return &registry{factories: map[string]Factory{}} }

func (g *registry) register(scheme string, f Factory) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, dup := g.factories[scheme]; dup {
		panic(fmt.Sprintf("secrets: Register called twice for scheme %q", scheme))
	}
	g.factories[scheme] = f
}

func (g *registry) build(cfg config.Config) (*Resolver, error) {
	g.mu.Lock()
	schemes := make([]string, 0, len(g.factories))
	for s := range g.factories {
		schemes = append(schemes, s)
	}
	g.mu.Unlock()
	sort.Strings(schemes)
	var provs []Provider
	for _, s := range schemes {
		g.mu.Lock()
		f := g.factories[s]
		g.mu.Unlock()
		p, err := f(cfg)
		if err != nil {
			return nil, fmt.Errorf("secrets: build provider %q: %w", s, err)
		}
		if p != nil {
			provs = append(provs, p)
		}
	}
	return NewResolver(provs, time.Duration(cfg.Timeouts.SecretCache), time.Now), nil
}

var global = newRegistry()

// Register adds a provider factory. It panics if the scheme is already
// registered.
func Register(scheme string, f Factory) { global.register(scheme, f) }

// Build constructs a Resolver from every registered factory, skipping
// providers that are disabled in cfg.
func Build(cfg config.Config) (*Resolver, error) { return global.build(cfg) }
