package daemon_test

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/keyhole-mcp/keyhole/internal/events"
)

type note struct {
	summary, body string
	critical      bool
}

type fakeNotifier struct{ got chan note }

func newFakeNotifier() *fakeNotifier { return &fakeNotifier{got: make(chan note, 100)} }

func (f *fakeNotifier) Notify(_ context.Context, summary, body string, critical bool) error {
	f.got <- note{summary, body, critical}
	return nil
}

func (f *fakeNotifier) count(wait time.Duration) int {
	n := 0
	deadline := time.After(wait)
	for {
		select {
		case <-f.got:
			n++
		case <-deadline:
			return n
		}
	}
}

func post(t *testing.T, url string, hdr map[string]string) int {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), "POST", url, strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode
}

func TestDaemonForbiddenOriginListedAndNotified(t *testing.T) {
	e := newEnv(t)
	e.start()
	st := e.apply(secretSpec(e)).Servers["srv"]
	hdr := map[string]string{"Origin": "http://evil.example"}
	for k, v := range st.Headers {
		hdr[k] = v
	}
	for range 2 {
		if code := post(t, st.URL, hdr); code != 403 {
			t.Fatalf("status %d", code)
		}
	}
	s, err := e.client.Status()
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Events) != 1 || s.Events[0].Kind != events.DataplaneForbidden || s.Events[0].Count != 2 {
		t.Fatalf("events %+v", s.Events)
	}
	if n := e.notes.count(300 * time.Millisecond); n != 1 {
		t.Fatalf("notifications = %d, want 1", n)
	}
	if err := e.client.AckEvents(s.Events[0].ID); err != nil {
		t.Fatal(err)
	}
	if s, _ := e.client.Status(); len(s.Events) != 0 {
		t.Fatalf("after ack: %+v", s.Events)
	}
}

func TestDaemonBadTokenNamesProject(t *testing.T) {
	e := newEnv(t)
	// The daemon stores the project with symlinks resolved, as on macOS,
	// where the temp dir under /var is a symlink to /private/var.
	real := e.project
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	e.project = link
	want, err := filepath.EvalSymlinks(real)
	if err != nil {
		t.Fatal(err)
	}
	e.start()
	st := e.apply(secretSpec(e)).Servers["srv"]
	if code := post(t, st.URL, map[string]string{"Authorization": "Bearer not-the-token"}); code != 401 {
		t.Fatalf("status %d", code)
	}
	s, _ := e.client.Status()
	if len(s.Events) != 1 {
		t.Fatalf("events %+v", s.Events)
	}
	ev := s.Events[0]
	if ev.Kind != events.DataplaneBadToken || ev.Project != want || ev.Server != "srv" {
		t.Fatalf("event %+v", ev)
	}
	if !strings.Contains(ev.Body, filepath.Base(want)) {
		t.Errorf("body %q lacks the project name", ev.Body)
	}
	for _, f := range []string{ev.Summary, ev.Body, ev.Project, ev.Profile, ev.Server} {
		if strings.Contains(f, "not-the-token") || strings.Contains(f, strings.TrimPrefix(st.Headers["Authorization"], "Bearer ")) {
			t.Fatalf("a token leaked into the event: %+v", ev)
		}
	}
}

func TestDaemonDesktopOffStillLists(t *testing.T) {
	e := newEnv(t)
	e.cfg.Notifications.Desktop = false
	e.start()
	st := e.apply(secretSpec(e)).Servers["srv"]
	post(t, st.URL, map[string]string{"Origin": "http://evil.example"})
	if s, _ := e.client.Status(); len(s.Events) != 1 {
		t.Fatalf("events %+v", s.Events)
	}
	if n := e.notes.count(300 * time.Millisecond); n != 0 {
		t.Fatalf("notified %d times with desktop = false", n)
	}
}
