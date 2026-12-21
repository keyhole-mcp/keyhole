package dataplane_test

import (
	"strings"
	"sync"
	"testing"

	"github.com/keyhole-mcp/keyhole/internal/dataplane"
	"github.com/keyhole-mcp/keyhole/internal/events"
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

func TestForbiddenOriginReports(t *testing.T) {
	var rec recorder
	e := newEnv(t, dataplane.WithReport(rec.report))
	if got := do(t, "POST", e.url, authed(map[string]string{"Origin": "http://evil.example"}), "{}").StatusCode; got != 403 {
		t.Fatalf("status %d", got)
	}
	got := rec.all()
	if len(got) != 1 || got[0].kind != events.DataplaneForbidden || got[0].src != (events.Source{}) {
		t.Fatalf("reported %+v", got)
	}
}

func TestBadTokenReports(t *testing.T) {
	var rec recorder
	e := newEnv(t, dataplane.WithReport(rec.report))
	if got := do(t, "POST", e.url, map[string]string{"Authorization": "Bearer wrong-token-value"}, "{}").StatusCode; got != 401 {
		t.Fatalf("status %d", got)
	}
	got := rec.all()
	if len(got) != 1 || got[0].kind != events.DataplaneBadToken {
		t.Fatalf("reported %+v", got)
	}
	if got[0].src.Profile != "p1" || got[0].src.Server != "srv" {
		t.Errorf("source %+v", got[0].src)
	}
	s := got[0].src
	for _, f := range []string{s.Profile, s.Server, s.Project, s.Detail} {
		if strings.Contains(f, "wrong-token-value") || strings.Contains(f, token) {
			t.Fatalf("a token leaked into the event: %+v", s)
		}
	}
}

func TestMissingTokenNoEvent(t *testing.T) {
	var rec recorder
	e := newEnv(t, dataplane.WithReport(rec.report))
	if got := do(t, "POST", e.url, nil, "{}").StatusCode; got != 401 {
		t.Fatalf("status %d", got)
	}
	if got := rec.all(); len(got) != 0 {
		t.Fatalf("reported %+v for a request without a token", got)
	}
}

func TestUnknownProfileNoEvent(t *testing.T) {
	var rec recorder
	e := newEnv(t, dataplane.WithReport(rec.report))
	if got := do(t, "POST", e.srv.URL+"/p/nope/srv/mcp", map[string]string{"Authorization": "Bearer wrong"}, "{}").StatusCode; got != 404 {
		t.Fatalf("status %d", got)
	}
	if got := rec.all(); len(got) != 0 {
		t.Fatalf("reported %+v", got)
	}
}

func TestValidRequestNoEvent(t *testing.T) {
	var rec recorder
	e := newEnv(t, dataplane.WithReport(rec.report))
	do(t, "POST", e.url, authed(nil), "{}")
	if got := rec.all(); len(got) != 0 {
		t.Fatalf("reported %+v", got)
	}
}
