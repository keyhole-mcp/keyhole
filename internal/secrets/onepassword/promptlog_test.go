package onepassword

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/keyhole-mcp/keyhole/internal/config"
	"github.com/keyhole-mcp/keyhole/internal/secrets"
)

// captureHandler records every log record it handles.
type captureHandler struct {
	mu   sync.Mutex
	recs []slog.Record
}

func (h *captureHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h *captureHandler) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	h.recs = append(h.recs, r.Clone())
	h.mu.Unlock()
	return nil
}
func (h *captureHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *captureHandler) WithGroup(string) slog.Handler      { return h }

func (h *captureHandler) records() []slog.Record {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]slog.Record(nil), h.recs...)
}

func attrs(r slog.Record) map[string]string {
	m := map[string]string{}
	r.Attrs(func(a slog.Attr) bool { m[a.Key] = a.Value.String(); return true })
	return m
}

// promptLazy returns a desktop-auth lazy logging to a capture handler, whose
// client creation fails with the error in fail (nil: succeeds).
func promptLazy(auth string, fail *atomic.Pointer[error]) (*lazy, *captureHandler, *atomic.Int32) {
	var n atomic.Int32
	h := &captureHandler{}
	l := newLazy(config.OnePasswordConfig{Auth: auth}, func(context.Context, config.OnePasswordConfig, string) (opAPI, error) {
		n.Add(1)
		if e := fail.Load(); e != nil {
			return nil, *e
		}
		return &fakeAPI{refs: map[string]string{"op://V/I/f": "v"}}, nil
	})
	l.log = slog.New(h)
	return l, h, &n
}

func TestDesktopPromptLoggedOncePerClientCreation(t *testing.T) {
	var fail atomic.Pointer[error]
	l, h, n := promptLazy("desktop", &fail)
	p := &opProvider{do: l.do}
	ctx := context.Background()
	for range 3 {
		if _, err := p.Resolve(ctx, "op://V/I/f"); err != nil {
			t.Fatal(err)
		}
	}
	if n.Load() != 1 {
		t.Fatalf("client created %d times, want 1", n.Load())
	}
	recs := h.records()
	if len(recs) != 1 {
		t.Fatalf("got %d log records, want 1 (cached client must not log): %v", len(recs), recs)
	}
	r := recs[0]
	if r.Level != slog.LevelInfo {
		t.Errorf("level = %v, want INFO", r.Level)
	}
	if r.Message != promptLogMessage {
		t.Errorf("message = %q, want %q", r.Message, promptLogMessage)
	}
	if got := attrs(r); len(got) != 1 || got["scheme"] != "op" {
		t.Errorf("attrs = %v, want only scheme=op", got)
	}
}

func TestDesktopPromptLogNamesOpEnvScheme(t *testing.T) {
	var fail atomic.Pointer[error]
	l, h, _ := promptLazy("desktop", &fail)
	p := &envProvider{do: l.do}
	if _, err := p.ResolveSet(context.Background(), "E"); err != nil {
		t.Fatal(err)
	}
	recs := h.records()
	if len(recs) != 1 || attrs(recs[0])["scheme"] != "op-env" {
		t.Fatalf("records = %v, want one with scheme=op-env", recs)
	}
}

func TestDesktopPromptNotLoggedDuringDenialCooldown(t *testing.T) {
	var fail atomic.Pointer[error]
	deny := error(errors.New(sdkDenial))
	fail.Store(&deny)
	l, h, n := promptLazy("desktop", &fail)
	clk := &testClock{t: time.Unix(1_000_000, 0)}
	l.now = clk.Now
	p := &opProvider{do: l.do}
	ctx := context.Background()
	for range 3 {
		if _, err := p.Resolve(ctx, "op://V/I/f"); err == nil {
			t.Fatal("want denial error")
		}
	}
	if n.Load() != 1 {
		t.Fatalf("client created %d times, want 1", n.Load())
	}
	if got := len(h.records()); got != 1 {
		t.Fatalf("got %d log records during cooldown, want 1 (the first prompt only)", got)
	}
	// After the cooldown keyhole asks again, and says so.
	clk.Advance(denialCooldown)
	fail.Store(nil)
	if _, err := p.Resolve(ctx, "op://V/I/f"); err != nil {
		t.Fatal(err)
	}
	if got := len(h.records()); got != 2 {
		t.Fatalf("got %d log records after the cooldown, want 2", got)
	}
}

func TestServiceAccountCreationNotLoggedAsPrompt(t *testing.T) {
	old := TokenLookup
	TokenLookup = func(context.Context, string) (string, error) { return "tok", nil }
	t.Cleanup(func() { TokenLookup = old })
	var fail atomic.Pointer[error]
	l, h, n := promptLazy("service-account", &fail)
	if _, err := (&opProvider{do: l.do}).Resolve(context.Background(), "op://V/I/f"); err != nil {
		t.Fatal(err)
	}
	if n.Load() != 1 {
		t.Fatalf("client created %d times, want 1", n.Load())
	}
	if got := h.records(); len(got) != 0 {
		t.Fatalf("service account logged %v, want nothing (no prompt)", got)
	}
}

func TestFactoryProvidersLogTheirScheme(t *testing.T) {
	for i, f := range []func(config.Config) (secrets.Provider, error){opFactory, envFactory} {
		cfg := config.Config{}
		cfg.Providers.OnePassword = config.OnePasswordConfig{Enabled: true, Auth: "desktop", Account: "promptlog-test-" + string(rune('a'+i))}
		p, err := f(cfg)
		if err != nil {
			t.Fatal(err)
		}
		l := sharedLazy(cfg.Providers.OnePassword, 0)
		h := &captureHandler{}
		l.mu.Lock()
		l.log = slog.New(h)
		l.mk = func(context.Context, config.OnePasswordConfig, string) (opAPI, error) {
			return &fakeAPI{refs: map[string]string{"op://V/I/f": "v"}, envs: map[string]map[string]string{"E": {"K": "v"}}}, nil
		}
		l.mu.Unlock()
		ref := "op://V/I/f"
		if p.Scheme() == "op-env" {
			ref = "E/K"
		}
		if _, err := p.Resolve(context.Background(), ref); err != nil {
			t.Fatal(err)
		}
		recs := h.records()
		if len(recs) != 1 || attrs(recs[0])["scheme"] != p.Scheme() {
			t.Fatalf("%s: records = %v, want one with scheme=%s", p.Scheme(), recs, p.Scheme())
		}
	}
}

// withPromptHint sets PromptHint for one test.
func withPromptHint(t *testing.T, hint string) {
	t.Helper()
	old := PromptHint
	PromptHint = hint
	t.Cleanup(func() { PromptHint = old })
}

func TestPromptLogIsNeutralWithoutHint(t *testing.T) {
	withPromptHint(t, "")
	var fail atomic.Pointer[error]
	l, h, _ := promptLazy("desktop", &fail)
	if _, err := (&opProvider{do: l.do}).Resolve(context.Background(), "op://V/I/f"); err != nil {
		t.Fatal(err)
	}
	recs := h.records()
	if len(recs) != 1 {
		t.Fatalf("got %d records, want 1", len(recs))
	}
	if recs[0].Message != "asking 1Password to authorize keyhole" {
		t.Errorf("message = %q, want the neutral line", recs[0].Message)
	}
	if got := attrs(recs[0]); len(got) != 1 || got["scheme"] != "op" {
		t.Errorf("attrs = %v, want only scheme=op (no hint unless the daemon sets one)", got)
	}
}

func TestPromptLogCarriesHintWhenSet(t *testing.T) {
	withPromptHint(t, "the hint")
	var fail atomic.Pointer[error]
	l, h, _ := promptLazy("desktop", &fail)
	if _, err := (&opProvider{do: l.do}).Resolve(context.Background(), "op://V/I/f"); err != nil {
		t.Fatal(err)
	}
	recs := h.records()
	if len(recs) != 1 {
		t.Fatalf("got %d records, want 1", len(recs))
	}
	if recs[0].Message != "asking 1Password to authorize keyhole" {
		t.Errorf("message = %q, want the neutral line", recs[0].Message)
	}
	if got := attrs(recs[0]); len(got) != 2 || got["scheme"] != "op" || got["hint"] != "the hint" {
		t.Errorf("attrs = %v, want scheme=op and hint", got)
	}
}

func TestHardenedPromptHintOnlyOnLinux(t *testing.T) {
	if got := HardenedPromptHint("linux"); !strings.Contains(got, "Unknown Application") {
		t.Errorf("linux hint = %q, want it to mention \"Unknown Application\"", got)
	}
	if got := HardenedPromptHint("darwin"); got != "" {
		t.Errorf("darwin hint = %q, want none", got)
	}
}
