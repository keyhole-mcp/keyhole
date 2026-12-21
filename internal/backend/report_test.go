package backend_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/keyhole-mcp/keyhole/internal/approval"
	"github.com/keyhole-mcp/keyhole/internal/backend"
	"github.com/keyhole-mcp/keyhole/internal/config"
	"github.com/keyhole-mcp/keyhole/internal/events"
	"github.com/keyhole-mcp/keyhole/internal/spec"
)

type reported struct {
	kind events.Kind
	src  events.Source
}

type recorder struct {
	mu  sync.Mutex
	got []reported
}

func (r *recorder) report(k events.Kind, s events.Source) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.got = append(r.got, reported{k, s})
}

func (r *recorder) all() []reported {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]reported(nil), r.got...)
}

func TestAutoDeniedReports(t *testing.T) {
	e := newEnv(t, time.Minute)
	var rec recorder
	gate := approval.NewGate(&approval.Fake{Answer: false}, config.ApprovalConfig{Headless: "deny", MaxDenials: 1}, time.Second)
	m := backend.NewManager(backend.Deps{Gate: gate, Resolver: e.resolver, Report: rec.report}, time.Minute)
	t.Cleanup(m.Close)
	d := e.def("p1", "s", false)
	d.ProjectDir = "/home/u/demo"

	if _, err := m.Acquire(context.Background(), d, backend.Listener{}); !errors.Is(err, approval.ErrDenied) {
		t.Fatalf("first: %v", err)
	}
	if got := rec.all(); len(got) != 0 {
		t.Fatalf("the user's own denial was reported: %+v", got)
	}
	if _, err := m.Acquire(context.Background(), d, backend.Listener{}); !errors.Is(err, approval.ErrAutoDenied) {
		t.Fatalf("second: %v", err)
	}
	got := rec.all()
	want := reported{events.AutoDenied, events.Source{Profile: "p1", Server: "s", Project: "/home/u/demo"}}
	if len(got) != 1 || got[0] != want {
		t.Fatalf("reported %+v, want %+v", got, want)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _ = m.Acquire(ctx, d, backend.Listener{})
	if got := rec.all(); len(got) != 1 {
		t.Fatalf("a cancelled acquire was reported: %+v", got)
	}
}

func TestRedirectRefusedReports(t *testing.T) {
	e := newEnv(t, time.Minute)
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer other.Close()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/mcp", http.StatusTemporaryRedirect)
	}))
	defer ts.Close()
	var rec recorder
	m := backend.NewManager(backend.Deps{Gate: e.gate, Resolver: e.resolver, Report: rec.report}, time.Minute)
	t.Cleanup(m.Close)
	d := backend.Def{Key: backend.Key{Profile: "p1", Server: "api"}, ProjectDir: "/home/u/demo",
		Spec: spec.Server{URL: ts.URL + "/mcp"}}
	if _, err := m.Acquire(context.Background(), d, backend.Listener{}); err == nil {
		t.Fatal("connect through a cross-origin redirect succeeded")
	}
	got := rec.all()
	if len(got) == 0 {
		t.Fatal("no event reported")
	}
	want := reported{events.RedirectRefused, events.Source{Profile: "p1", Server: "api", Project: "/home/u/demo"}}
	for _, g := range got {
		if g != want {
			t.Errorf("reported %+v, want %+v", g, want)
		}
	}
}
