package events

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

// clock is a settable time source.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func newClock() *clock { return &clock{t: time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)} }

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) Add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

type call struct {
	summary, body string
	critical      bool
}

// fakeNotifier records calls on a channel. errs, if set, supplies the
// result of each call in order (nil once exhausted).
type fakeNotifier struct {
	calls chan call
	mu    sync.Mutex
	errs  []error
	block chan struct{}
}

func newFake() *fakeNotifier { return &fakeNotifier{calls: make(chan call, 1000)} }

func (f *fakeNotifier) Notify(ctx context.Context, summary, body string, critical bool) error {
	if f.block != nil {
		select {
		case <-f.block:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	f.mu.Lock()
	var err error
	if len(f.errs) > 0 {
		err, f.errs = f.errs[0], f.errs[1:]
	}
	f.mu.Unlock()
	f.calls <- call{summary, body, critical}
	return err
}

// expectCalls waits for exactly n calls, then checks no more arrive soon.
func (f *fakeNotifier) expectCalls(t *testing.T, n int) []call {
	t.Helper()
	var got []call
	for len(got) < n {
		select {
		case c := <-f.calls:
			got = append(got, c)
		case <-time.After(2 * time.Second):
			t.Fatalf("got %d notifications, want %d", len(got), n)
		}
	}
	select {
	case c := <-f.calls:
		t.Fatalf("unexpected extra notification %+v", c)
	case <-time.After(50 * time.Millisecond):
	}
	return got
}

func newTestRecorder(t *testing.T, n Notifier, log *slog.Logger) (*Recorder, *clock) {
	t.Helper()
	c := newClock()
	if log == nil {
		log = slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))
	}
	r := NewRecorder(Options{Notifier: n, Now: c.Now, Log: log})
	t.Cleanup(r.Close)
	return r, c
}

func TestReportMergesRepeats(t *testing.T) {
	r, c := newTestRecorder(t, nil, nil)
	src := Source{Profile: "p", Server: "s", Project: "/x/demo"}
	r.Report(DataplaneBadToken, src)
	first, _ := r.List()
	c.Add(time.Minute)
	r.Report(DataplaneBadToken, src)
	evs, _ := r.List()
	if len(evs) != 1 {
		t.Fatalf("got %d events, want 1", len(evs))
	}
	e := evs[0]
	if e.Count != 2 {
		t.Errorf("Count = %d, want 2", e.Count)
	}
	if !e.Last.Equal(c.Now()) || !e.First.Equal(first[0].First) {
		t.Errorf("First/Last = %v/%v", e.First, e.Last)
	}
	if e.ID <= first[0].ID {
		t.Errorf("ID %d not above first ID %d", e.ID, first[0].ID)
	}
}

func TestNotifyRateLimit(t *testing.T) {
	f := newFake()
	r, c := newTestRecorder(t, f, nil)
	r.Report(DataplaneForbidden, Source{})
	c.Add(time.Minute)
	r.Report(DataplaneForbidden, Source{})
	got := f.expectCalls(t, 1)
	if got[0].summary != "Blocked a web page" || !got[0].critical {
		t.Errorf("notification = %+v", got[0])
	}
	c.Add(10 * time.Minute)
	r.Report(DataplaneForbidden, Source{})
	f.expectCalls(t, 1)
}

func TestAutoDeniedNotifiesOncePerLifetime(t *testing.T) {
	f := newFake()
	r, c := newTestRecorder(t, f, nil)
	r.Report(AutoDenied, Source{Profile: "p", Server: "s", Project: "/x/demo", Detail: "3"})
	c.Add(24 * time.Hour)
	r.Report(AutoDenied, Source{Profile: "p", Server: "s", Project: "/x/demo", Detail: "3"})
	got := f.expectCalls(t, 1)
	if got[0].critical {
		t.Error("auto_denied should not be critical")
	}
	r.Report(AutoDenied, Source{Profile: "p", Server: "s2", Project: "/x/demo", Detail: "3"})
	f.expectCalls(t, 1)
}

func TestAckKeepsRepeatAfterSnapshot(t *testing.T) {
	r, _ := newTestRecorder(t, nil, nil)
	src := Source{Profile: "p", Server: "s"}
	r.Report(DataplaneBadToken, src)
	snap, _ := r.List()
	r.Report(DataplaneBadToken, src)
	r.Ack(snap[len(snap)-1].ID)
	evs, _ := r.List()
	if len(evs) != 1 || evs[0].Count != 2 {
		t.Fatalf("after ack: %+v, want one event with Count 2", evs)
	}
}

func TestAckRemovesUpTo(t *testing.T) {
	r, _ := newTestRecorder(t, nil, nil)
	r.Report(DataplaneBadToken, Source{Profile: "p", Server: "a"})
	r.Report(DataplaneBadToken, Source{Profile: "p", Server: "b"})
	evs, _ := r.List()
	r.Ack(evs[0].ID)
	left, _ := r.List()
	if len(left) != 1 || left[0].Server != "b" {
		t.Fatalf("after Ack(first): %+v", left)
	}
	r.Ack(left[0].ID)
	r.Report(DataplaneBadToken, Source{Profile: "p", Server: "b"})
	again, _ := r.List()
	if len(again) != 1 || again[0].Count != 1 {
		t.Fatalf("report after ack: %+v, want fresh entry", again)
	}
}

func TestCapDropsOldest(t *testing.T) {
	r, _ := newTestRecorder(t, nil, nil)
	for i := range maxEvents + 1 {
		r.Report(DataplaneBadToken, Source{Profile: "p", Server: fmt.Sprint(i)})
	}
	evs, dropped := r.List()
	if len(evs) != maxEvents || dropped != 1 {
		t.Fatalf("len=%d dropped=%d", len(evs), dropped)
	}
	if evs[0].Server != "1" {
		t.Errorf("oldest kept = %q, want 1", evs[0].Server)
	}
	r.Ack(evs[len(evs)-1].ID)
	if _, dropped := r.List(); dropped != 0 {
		t.Errorf("dropped after ack = %d, want 0", dropped)
	}
}

func TestReportFloodDoesNotBlock(t *testing.T) {
	f := newFake()
	f.block = make(chan struct{}) // never released: the sender is stuck
	r, _ := newTestRecorder(t, f, nil)
	start := time.Now()
	for i := range 10000 {
		r.Report(DataplaneBadToken, Source{Profile: "p", Server: fmt.Sprint(i)})
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("10000 reports took %v", d)
	}
	if evs, _ := r.List(); len(evs) != maxEvents {
		t.Errorf("len = %d, want %d", len(evs), maxEvents)
	}
}

// syncBuf is a goroutine-safe log buffer.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func TestNotifyFailureKeepsEvent(t *testing.T) {
	f := newFake()
	boom := errors.New("no bus")
	f.errs = []error{boom, boom, boom, nil, boom}
	var buf syncBuf
	log := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	r, c := newTestRecorder(t, f, log)
	for i := range 3 {
		r.Report(DataplaneBadToken, Source{Profile: "p", Server: fmt.Sprint(i)})
	}
	f.expectCalls(t, 3)
	if evs, _ := r.List(); len(evs) != 3 {
		t.Fatalf("events = %d, want 3", len(evs))
	}
	if n := strings.Count(buf.String(), "notification failed"); n != 1 {
		t.Fatalf("failure lines after 3 failures = %d, want 1\n%s", n, buf.String())
	}
	c.Add(time.Second)
	r.Report(DataplaneBadToken, Source{Profile: "p", Server: "ok"})
	r.Report(DataplaneBadToken, Source{Profile: "p", Server: "fail"})
	f.expectCalls(t, 2)
	if n := strings.Count(buf.String(), "notification failed"); n != 2 {
		t.Fatalf("failure lines = %d, want 2\n%s", n, buf.String())
	}
}

func TestLogsOnlyNewKinds(t *testing.T) {
	var buf syncBuf
	log := slog.New(slog.NewTextHandler(&buf, nil))
	r, c := newTestRecorder(t, nil, log)
	r.Report(DataplaneBadToken, Source{Profile: "p", Server: "s"})
	c.Add(time.Minute)
	r.Report(DataplaneBadToken, Source{Profile: "p", Server: "s"})
	out := buf.String()
	if n := strings.Count(out, "security event"); n != 1 {
		t.Fatalf("lines = %d, want 1\n%s", n, out)
	}
	for _, want := range []string{"kind=dataplane_bad_token", "profile=p", "server=s", "level=WARN"} {
		if !strings.Contains(out, want) {
			t.Errorf("log line lacks %q: %s", want, out)
		}
	}
	r.Report(ControlOtherUser, Source{Detail: "1001"})
	r.Report(AutoDenied, Source{Profile: "p", Server: "s", Detail: "3"})
	if n := strings.Count(buf.String(), "security event"); n != 1 {
		t.Errorf("control/auto_denied were logged by the recorder:\n%s", buf.String())
	}
	c.Add(notifyWindow)
	r.Report(DataplaneBadToken, Source{Profile: "p", Server: "s"})
	if n := strings.Count(buf.String(), "security event"); n != 2 {
		t.Errorf("lines after window = %d, want 2", n)
	}
}

func TestTextCopy(t *testing.T) {
	proj := "/home/u/Projects/demo"
	tests := []struct {
		k             Kind
		s             Source
		summary, body string
	}{
		{ControlOtherUser, Source{Detail: "1001"}, "Blocked another user", "uid 1001 tried to use keyhole's control socket."},
		{ControlPeerUnknown, Source{}, "Blocked unknown connection", "Could not identify a caller on keyhole's control socket."},
		{AutoDenied, Source{Server: "playwright", Project: proj, Detail: "3"}, "playwright still trying to start", "Denied 3 times in demo. Likely your agent reconnecting; remove it from keyhole.json if unwanted."},
		{RedirectRefused, Source{Server: "api", Project: proj}, "Blocked redirect from api", "It redirected to another site; headers not sent. If it moved, update its URL."},
		{DataplaneForbidden, Source{}, "Blocked a web page", "A request with a foreign Host or Origin was refused."},
		{DataplaneBadToken, Source{Server: "api", Project: proj}, "Wrong token for api", "In demo. Removed and re-applied it? Restart your agent."},
		{ControlOtherUser, Source{Detail: "0"}, "Blocked root", "root tried keyhole's control socket. Ran keyhole with sudo? Run it without."},
	}
	for _, tt := range tests {
		s, b := Text(tt.k, tt.s)
		if s != tt.summary || b != tt.body {
			t.Errorf("%s: got %q / %q", tt.k, s, b)
		}
		short := tt.s
		short.Server = "srv"
		s, b = Text(tt.k, short)
		if utf8.RuneCountInString(s) > 32 || utf8.RuneCountInString(b) > 110 {
			t.Errorf("%s: too long: %d / %d runes", tt.k, utf8.RuneCountInString(s), utf8.RuneCountInString(b))
		}
	}
}

func TestCritical(t *testing.T) {
	for k, want := range map[Kind]bool{
		ControlOtherUser: true, ControlPeerUnknown: true, DataplaneForbidden: true,
		AutoDenied: false, RedirectRefused: false, DataplaneBadToken: false,
	} {
		if Critical(k, Source{Detail: "1001"}) != want {
			t.Errorf("Critical(%s) = %v", k, !want)
		}
	}
	// root is most often the user's own sudo: not an alarm.
	if Critical(ControlOtherUser, Source{Detail: "0"}) {
		t.Error("a root peer is critical")
	}
}

func TestReportAfterCloseOnlyRecords(t *testing.T) {
	f := newFake()
	r, _ := newTestRecorder(t, f, nil)
	r.Close()
	r.Report(DataplaneForbidden, Source{})
	if evs, _ := r.List(); len(evs) != 1 {
		t.Fatalf("events = %d", len(evs))
	}
	f.expectCalls(t, 0)
}

func TestRecorderRace(t *testing.T) {
	r, _ := newTestRecorder(t, newFake(), nil)
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 200 {
				r.Report(DataplaneBadToken, Source{Profile: "p", Server: fmt.Sprint(g, i%7)})
				if evs, _ := r.List(); len(evs) > 0 && i%10 == 0 {
					r.Ack(evs[0].ID)
				}
			}
		}()
	}
	wg.Wait()
}

func TestFloodOneKeyOneNotificationOneLogLine(t *testing.T) {
	f := newFake()
	var buf syncBuf
	r, _ := newTestRecorder(t, f, slog.New(slog.NewTextHandler(&buf, nil)))
	start := time.Now()
	for range 10000 {
		r.Report(DataplaneBadToken, Source{Profile: "p", Server: "s"})
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("10000 reports took %v", d)
	}
	evs, _ := r.List()
	if len(evs) != 1 || evs[0].Count != 10000 {
		t.Fatalf("events %+v, want one with Count 10000", evs)
	}
	f.expectCalls(t, 1)
	if n := strings.Count(buf.String(), "security event"); n != 1 {
		t.Fatalf("log lines = %d, want 1", n)
	}
}

func TestOtherUserEntriesPerUID(t *testing.T) {
	f := newFake()
	r, _ := newTestRecorder(t, f, nil)
	r.Report(ControlOtherUser, Source{Detail: "0"})
	r.Report(ControlOtherUser, Source{Detail: "1001"})
	evs, _ := r.List()
	if len(evs) != 2 || evs[0].Summary != "Blocked root" || evs[1].Summary != "Blocked another user" {
		t.Fatalf("events %+v, want one per uid", evs)
	}
	got := f.expectCalls(t, 2)
	if got[0].critical || !got[1].critical {
		t.Errorf("critical = %v/%v, want root normal and uid 1001 critical", got[0].critical, got[1].critical)
	}
}
