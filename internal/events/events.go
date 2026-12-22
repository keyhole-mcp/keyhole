// Package events records security events in memory, raises a desktop
// notification for each (rate limited) and lists them until the user
// acknowledges them. Events carry names only (profile, server, project,
// a peer uid or a denial count), never a secret value, token, header value
// or backend URL.
package events

import (
	"context"
	"log/slog"
	"slices"
	"sync"
	"time"
)

// Kind identifies a security event.
type Kind string

// The security events the daemon reports.
const (
	ControlOtherUser   Kind = "control_other_user"
	ControlPeerUnknown Kind = "control_peer_unknown"
	AutoDenied         Kind = "auto_denied"
	RedirectRefused    Kind = "redirect_refused"
	DataplaneForbidden Kind = "dataplane_forbidden"
	DataplaneBadToken  Kind = "dataplane_bad_token"
)

const (
	// notifyWindow is the minimum time between two notifications (and two
	// recorder log lines) for the same key: kind, profile and server, and
	// for control_other_user the uid (keyOf).
	notifyWindow = 10 * time.Minute
	// maxEvents caps the unacknowledged list; the oldest are dropped.
	maxEvents = 100
	// queueLen bounds pending notifications; more are dropped, not waited for.
	queueLen = 16
	// notifyTimeout bounds one notification.
	notifyTimeout = 5 * time.Second
)

// Source names where an event happened. Every field is non-secret: Detail
// holds a peer uid or a denial count.
type Source struct{ Profile, Server, Project, Detail string }

// ReportFunc reports an event. A nil ReportFunc means "do not report";
// callers check before calling.
type ReportFunc func(Kind, Source)

// Event is one entry of the list. Repeats with the same key (kind, profile
// and server, and for control_other_user the uid) merge into one entry,
// which then gets a new, higher ID.
type Event struct {
	ID      uint64    `json:"id"`
	Kind    Kind      `json:"kind"`
	Profile string    `json:"profile,omitempty"`
	Server  string    `json:"server,omitempty"`
	Project string    `json:"project,omitempty"`
	Summary string    `json:"summary"`
	Body    string    `json:"body"`
	First   time.Time `json:"first"`
	Last    time.Time `json:"last"`
	Count   int       `json:"count"`

	key key // the merge key; not part of the API
}

// Notifier shows a desktop notification.
type Notifier interface {
	Notify(ctx context.Context, summary, body string, critical bool) error
}

// Options configure a Recorder.
type Options struct {
	Notifier Notifier         // nil: list and log only
	Now      func() time.Time // default time.Now
	Log      *slog.Logger     // default slog.Default()
}

type key struct {
	kind            Kind
	profile, server string
	// uid separates control_other_user entries: root (usually the user's
	// own sudo) and another user are different events.
	uid string
}

// keyOf returns the merge and rate-limit key of an event.
func keyOf(k Kind, s Source) key {
	kk := key{kind: k, profile: s.Profile, server: s.Server}
	if k == ControlOtherUser {
		kk.uid = s.Detail
	}
	return kk
}

type note struct {
	summary, body string
	critical      bool
}

// Recorder is safe for concurrent use. Report never blocks on a
// notification.
type Recorder struct {
	notifier Notifier
	now      func() time.Time
	log      *slog.Logger

	mu       sync.Mutex
	list     []*Event // ascending ID
	byKey    map[key]*Event
	nextID   uint64
	dropped  int
	notified map[key]time.Time
	logged   map[key]time.Time
	closed   bool

	queue  chan note
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
}

// NewRecorder starts a Recorder; Close stops its sender.
func NewRecorder(o Options) *Recorder {
	r := &Recorder{
		notifier: o.Notifier, now: o.Now, log: o.Log,
		byKey: map[key]*Event{}, notified: map[key]time.Time{}, logged: map[key]time.Time{},
		queue: make(chan note, queueLen), done: make(chan struct{}),
	}
	if r.now == nil {
		r.now = time.Now
	}
	if r.log == nil {
		r.log = slog.Default()
	}
	r.ctx, r.cancel = context.WithCancel(context.Background())
	go r.send()
	return r
}

// Report records an event, notifies unless rate limited, and logs the
// kinds that have no log line of their own.
func (r *Recorder) Report(k Kind, s Source) {
	now := r.now()
	kk := keyOf(k, s)
	summary, body := Text(k, s)

	r.mu.Lock()
	defer r.mu.Unlock()
	r.nextID++
	if e, ok := r.byKey[kk]; ok {
		e.Count++
		e.Last, e.ID, e.Summary, e.Body = now, r.nextID, summary, body
		if s.Project != "" {
			e.Project = s.Project
		}
		i := slices.Index(r.list, e)
		r.list = append(slices.Delete(r.list, i, i+1), e)
	} else {
		e := &Event{ID: r.nextID, Kind: k, Profile: s.Profile, Server: s.Server, Project: s.Project,
			Summary: summary, Body: body, First: now, Last: now, Count: 1, key: kk}
		r.list = append(r.list, e)
		r.byKey[kk] = e
		if len(r.list) > maxEvents {
			old := r.list[0]
			r.list = slices.Delete(r.list, 0, 1)
			delete(r.byKey, old.key)
			r.dropped++
		}
	}

	if logsItself(k) && due(r.logged, kk, now) {
		r.logged[kk] = now
		r.log.Warn("security event", "kind", string(k), "profile", s.Profile, "server", s.Server,
			"count", r.byKey[kk].Count)
	}

	if r.notifier == nil || r.closed {
		return
	}
	if at, ok := r.notified[kk]; ok && (k == AutoDenied || now.Sub(at) < notifyWindow) {
		return
	}
	select {
	case r.queue <- note{summary, body, Critical(k, s)}:
		r.notified[kk] = now
	default: // queue full: the event stays listed
	}
}

// due reports whether key k was not stamped within notifyWindow, and
// forgets expired stamps.
func due(m map[key]time.Time, k key, now time.Time) bool {
	at, ok := m[k]
	if ok && now.Sub(at) >= notifyWindow {
		delete(m, k)
		ok = false
	}
	return !ok
}

// logsItself reports whether the recorder writes the log line for k: the
// other kinds are already logged where they happen.
func logsItself(k Kind) bool {
	return k == RedirectRefused || k == DataplaneForbidden || k == DataplaneBadToken
}

// Critical reports whether the event is shown as a critical notification.
// A root peer on the control socket is not: it is most often the user's
// own sudo.
func Critical(k Kind, s Source) bool {
	if k == ControlOtherUser && s.Detail == "0" {
		return false
	}
	return k == ControlOtherUser || k == ControlPeerUnknown || k == DataplaneForbidden
}

// List returns copies of the unacknowledged events, oldest first, and the
// number dropped since the last Ack.
func (r *Recorder) List() ([]Event, int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Event, len(r.list))
	for i, e := range r.list {
		out[i] = *e
	}
	return out, r.dropped
}

// Ack acknowledges the events with ID <= upTo and resets the dropped count.
func (r *Recorder) Ack(upTo uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.list = slices.DeleteFunc(r.list, func(e *Event) bool {
		if e.ID > upTo {
			return false
		}
		delete(r.byKey, e.key)
		return true
	})
	r.dropped = 0
}

// Close stops the sender and cancels a notification in progress. Reports
// after Close are recorded but not notified. Close is idempotent.
func (r *Recorder) Close() {
	r.mu.Lock()
	already := r.closed
	r.closed = true
	r.mu.Unlock()
	if already {
		return
	}
	r.cancel()
	<-r.done
}

// send delivers queued notifications one at a time. It logs a failure at
// debug level once per streak of failures.
func (r *Recorder) send() {
	defer close(r.done)
	failing := false
	for {
		select {
		case <-r.ctx.Done():
			return
		case n := <-r.queue:
			ctx, cancel := context.WithTimeout(r.ctx, notifyTimeout)
			err := r.notifier.Notify(ctx, n.summary, n.body, n.critical)
			cancel()
			switch {
			case err == nil:
				failing = false
			case !failing:
				failing = true
				r.log.Debug("security event: notification failed", "err", err)
			}
		}
	}
}
