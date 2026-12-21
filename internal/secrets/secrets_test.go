package secrets

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/keyhole-mcp/keyhole/internal/config"
	"github.com/keyhole-mcp/keyhole/internal/subst"
)

const plain = "s3cr3t-plaintext"

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func TestValueRedacted(t *testing.T) {
	v := NewValue(plain)
	out := fmt.Sprintf("%v %s %+v %#v %x %q %d", v, v, v, v, v, v, v)
	var buf bytes.Buffer
	slog.New(slog.NewJSONHandler(&buf, nil)).Info("x", "v", v, "p", &v)
	j, err := json.Marshal(map[string]Value{"k": v})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{out, buf.String(), string(j)} {
		if strings.Contains(s, plain) {
			t.Fatalf("plaintext leaked: %s", s)
		}
	}
	if !strings.Contains(out, "[REDACTED]") || !strings.Contains(buf.String(), "[REDACTED]") || !strings.Contains(string(j), `"[REDACTED]"`) {
		t.Fatalf("missing marker: %s | %s | %s", out, buf.String(), j)
	}
	if v.Reveal() != plain {
		t.Fatal("Reveal broken")
	}
}

func newFake() *Fake {
	return &Fake{Values: map[string]string{"gh": plain}, Sets: map[string]map[string]string{"dev": {"A": "1"}}}
}

func TestResolverCachesWithinTTL(t *testing.T) {
	f, c := newFake(), &clock{time.Unix(1000, 0)}
	r := NewResolver([]Provider{f}, time.Minute, c.now)
	ref := subst.Ref{Scheme: "fake", Path: "gh"}
	for i := 0; i < 2; i++ {
		v, err := r.Resolve(context.Background(), ref)
		if err != nil || v.Reveal() != plain {
			t.Fatalf("%v", err)
		}
	}
	if f.CallCount() != 1 {
		t.Fatalf("calls=%d", f.CallCount())
	}
	c.t = c.t.Add(2 * time.Minute)
	if _, err := r.Resolve(context.Background(), ref); err != nil {
		t.Fatal(err)
	}
	if f.CallCount() != 2 {
		t.Fatalf("calls=%d", f.CallCount())
	}
}

func TestResolveSetCaches(t *testing.T) {
	f, c := newFake(), &clock{time.Unix(1000, 0)}
	r := NewResolver([]Provider{f}, time.Minute, c.now)
	for i := 0; i < 2; i++ {
		m, err := r.ResolveSet(context.Background(), "fake", "dev")
		if err != nil || m["A"].Reveal() != "1" {
			t.Fatal(err)
		}
	}
	if f.CallCount() != 1 {
		t.Fatalf("calls=%d", f.CallCount())
	}
	c.t = c.t.Add(2 * time.Minute)
	_, _ = r.ResolveSet(context.Background(), "fake", "dev")
	if f.CallCount() != 2 {
		t.Fatalf("calls=%d", f.CallCount())
	}
}

func TestFlushClearsCache(t *testing.T) {
	f := newFake()
	r := NewResolver([]Provider{f}, time.Hour, time.Now)
	ref := subst.Ref{Scheme: "fake", Path: "gh"}
	_, _ = r.Resolve(context.Background(), ref)
	_, _ = r.ResolveSet(context.Background(), "fake", "dev")
	r.Flush()
	_, _ = r.Resolve(context.Background(), ref)
	_, _ = r.ResolveSet(context.Background(), "fake", "dev")
	if f.CallCount() != 4 {
		t.Fatalf("calls=%d", f.CallCount())
	}
}

func TestUnknownSchemeError(t *testing.T) {
	r := NewResolver([]Provider{newFake()}, time.Minute, time.Now)
	_, err := r.Resolve(context.Background(), subst.Ref{Scheme: "keyring", Path: "x"})
	if err == nil || !strings.Contains(err.Error(), "keyring") {
		t.Fatalf("err=%v", err)
	}
	if _, err := r.ResolveSet(context.Background(), "nope", "x"); err == nil {
		t.Fatal("want error")
	}
}

type plainProv struct{}

func (plainProv) Scheme() string { return "plain" }
func (plainProv) Resolve(context.Context, string) (Value, error) {
	return NewValue("x"), nil
}

func TestResolveSetRequiresSetProvider(t *testing.T) {
	r := NewResolver([]Provider{plainProv{}}, time.Minute, time.Now)
	if _, err := r.ResolveSet(context.Background(), "plain", "x"); err == nil {
		t.Fatal("want error")
	}
}

type errProv struct{ err error }

func (errProv) Scheme() string { return "bad" }
func (e errProv) Resolve(context.Context, string) (Value, error) {
	return Value{}, e.err
}

func TestErrorsDoNotLeakValues(t *testing.T) {
	r := NewResolver([]Provider{errProv{errors.New("backend exploded")}}, time.Minute, time.Now)
	ref := subst.Ref{Scheme: "bad", Path: "item"}
	_, err := r.Resolve(context.Background(), ref)
	if err == nil || !strings.Contains(err.Error(), ref.String()) || !strings.Contains(err.Error(), "backend exploded") {
		t.Fatalf("err=%v", err)
	}
	f := newFake()
	r = NewResolver([]Provider{f}, time.Minute, time.Now)
	_, err = r.Resolve(context.Background(), subst.Ref{Scheme: "fake", Path: "missing"})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("err=%v", err)
	}
	if strings.Contains(err.Error(), plain) {
		t.Fatal("leak")
	}
}

func TestConcurrentResolve(t *testing.T) {
	r := NewResolver([]Provider{newFake()}, time.Minute, time.Now)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = r.Resolve(context.Background(), subst.Ref{Scheme: "fake", Path: "gh"})
			r.Flush()
		}()
	}
	wg.Wait()
}

func TestBuildSkipsDisabledAndRegistryPanics(t *testing.T) {
	reg := newRegistry()
	reg.register("fake", func(config.Config) (Provider, error) { return newFake(), nil })
	reg.register("off", func(config.Config) (Provider, error) { return nil, nil })
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("expected panic on duplicate")
			}
		}()
		reg.register("fake", nil)
	}()
	r, err := reg.build(config.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if s := r.Schemes(); len(s) != 1 || s[0] != "fake" {
		t.Fatalf("schemes=%v", s)
	}
}

type holder struct {
	name  string
	token Value
}

func TestValueRedactedAsUnexportedField(t *testing.T) {
	h := holder{"a", NewValue(plain)}
	var outs []string
	for _, x := range []any{h, &h} {
		outs = append(outs, fmt.Sprintf("%v|%+v|%#v|%s", x, x, x, x))
		for _, mk := range []func(*bytes.Buffer) *slog.Logger{
			func(b *bytes.Buffer) *slog.Logger { return slog.New(slog.NewTextHandler(b, nil)) },
			func(b *bytes.Buffer) *slog.Logger { return slog.New(slog.NewJSONHandler(b, nil)) },
		} {
			var b bytes.Buffer
			mk(&b).Info("x", "h", x)
			outs = append(outs, b.String())
		}
	}
	for _, o := range outs {
		if strings.Contains(o, plain) {
			t.Fatalf("plaintext leaked: %s", o)
		}
	}
}

type leakyProv struct{ calls int }

func (*leakyProv) Scheme() string { return "leaky" }
func (l *leakyProv) Resolve(context.Context, string) (Value, error) {
	l.calls++
	v := NewValue(plain)
	return v, fmt.Errorf("lookup failed (value %v)", v)
}

func TestErrorPathDoesNotLeakOrCacheValue(t *testing.T) {
	p := &leakyProv{}
	r := NewResolver([]Provider{p}, time.Minute, time.Now)
	ref := subst.Ref{Scheme: "leaky", Path: "x"}
	for i := 0; i < 2; i++ {
		v, err := r.Resolve(context.Background(), ref)
		if err == nil || strings.Contains(err.Error(), plain) || v.Reveal() != "" {
			t.Fatalf("v=%q err=%v", v.Reveal(), err)
		}
	}
	if p.calls != 2 {
		t.Fatalf("error result was cached: calls=%d", p.calls)
	}
}

type flushProvider struct {
	Fake
	flushed int
}

func (p *flushProvider) Flush() { p.flushed++ }

func TestFlushReachesProviders(t *testing.T) {
	p := &flushProvider{Fake: Fake{SchemeName: "keyring"}}
	r := NewResolver([]Provider{p}, time.Minute, nil)
	r.Flush()
	if p.flushed != 1 {
		t.Fatalf("provider flushed %d times, want 1", p.flushed)
	}
}
