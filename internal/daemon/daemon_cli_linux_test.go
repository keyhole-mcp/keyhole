//go:build linux

package daemon_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/keyhole-mcp/keyhole/internal/approval"
	"github.com/keyhole-mcp/keyhole/internal/control"
	"github.com/keyhole-mcp/keyhole/internal/spec"
)

// noGUI runs the daemon's own approver with a dialog that reports ErrNoGUI,
// so no real dialog can appear whatever the session provides. DISPLAY and
// WAYLAND_DISPLAY are cleared as well, in case the fake is ever bypassed.
func noGUI(t *testing.T, e *env) {
	t.Helper()
	t.Setenv("DISPLAY", "")
	t.Setenv("WAYLAND_DISPLAY", "")
	e.realApprover = true
	e.gui = noDialog{}
}

type noDialog struct{}

func (noDialog) Ask(context.Context, approval.Request) (bool, error) { return false, approval.ErrNoGUI }

func TestHeadlessCLIQueue(t *testing.T) {
	e := newEnv(t)
	noGUI(t, e)
	e.cfg.Approval.Headless = "cli"
	e.start()

	decide := func(f map[string]string, approve bool) control.ServerStatus {
		t.Helper()
		type result struct {
			r   control.ApplyResponse
			err error
		}
		done := make(chan result, 1)
		go func() {
			r, err := e.client.Apply(context.Background(), control.ApplyRequest{ProjectDir: e.project, Spec: e.spec(f)})
			done <- result{r, err}
		}()
		deadline := time.Now().Add(10 * time.Second)
		for {
			ap, err := e.client.Approvals()
			if err != nil {
				t.Fatal(err)
			}
			if len(ap.Pending) == 1 {
				id := ap.Pending[0].ID
				if ap.Pending[0].Request.Server != "srv" {
					t.Fatalf("pending %+v", ap.Pending[0])
				}
				if approve {
					err = e.client.Approve(id)
				} else {
					err = e.client.Deny(id)
				}
				if err != nil {
					t.Fatal(err)
				}
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("no pending approval")
			}
			time.Sleep(10 * time.Millisecond)
		}
		res := <-done
		if res.err != nil {
			t.Fatal(res.err)
		}
		return res.r.Servers["srv"]
	}
	if st := decide(map[string]string{"TOKEN": "${keyring:tok}"}, true); st.Status != control.StatusReady {
		t.Fatalf("approved: %+v", st)
	}
	if st := decide(map[string]string{"TOKEN": "${keyring:tok}", "X": "1"}, false); st.Status != control.StatusDenied {
		t.Fatalf("denied: %+v", st)
	}
}

func TestHeadlessDenyNoGUIError(t *testing.T) {
	e := newEnv(t)
	noGUI(t, e)
	e.start()
	st := e.apply(secretSpec(e)).Servers["srv"]
	if st.Status != control.StatusError || st.Error == "" {
		t.Fatalf("got %+v", st)
	}
}

// waitPending waits until the CLI queue holds n requests and returns them,
// oldest first.
func waitPending(t *testing.T, e *env, n int) []approval.PendingEntry {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		ap, err := e.client.Approvals()
		if err != nil {
			t.Fatal(err)
		}
		if len(ap.Pending) == n {
			return ap.Pending
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d pending, want %d", len(ap.Pending), n)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// status offers the id of the CLI request for the applied spec of this
// profile's server, never one for an older spec of it or for another
// profile's server of the same name. The gate asks one request at a time,
// so only the first is in the CLI queue; the others wait behind it.
func TestBuiltinStatusPendingIDMatchesAppliedSpec(t *testing.T) {
	e := newEnv(t)
	noGUI(t, e)
	e.cfg.Approval.Headless = "cli"
	e.start()

	type applied struct {
		r   control.ApplyResponse
		err error
	}
	applyAsync := func(dir string, f spec.File) <-chan applied {
		done := make(chan applied, 1)
		go func() {
			r, err := e.client.Apply(context.Background(), control.ApplyRequest{ProjectDir: dir, Harness: "claude", Spec: f})
			done <- applied{r, err}
		}()
		return done
	}
	decide := func(f spec.File, approve bool) control.ApplyResponse {
		t.Helper()
		done := applyAsync(e.project, f)
		id := waitPending(t, e, 1)[0].ID
		if approve {
			if err := e.client.Approve(id); err != nil {
				t.Fatal(err)
			}
		} else if err := e.client.Deny(id); err != nil {
			t.Fatal(err)
		}
		res := <-done
		if res.err != nil {
			t.Fatal(res.err)
		}
		return res.r
	}
	call := func(st control.ServerStatus) <-chan error {
		done := make(chan error, 1)
		go func() { _, err := callEnv(t, st, "TOKEN"); done <- err }()
		return done
	}
	status := func(r control.ApplyResponse) (string, string) {
		out, _ := builtinStatus(t, r.Servers["keyhole"])
		return out.Servers[0].State, out.Servers[0].Next
	}

	a := e.spec(map[string]string{"TOKEN": "${keyring:tok}"})
	b := e.spec(map[string]string{"TOKEN": "${keyring:tok}", "X": "1"})
	decide(b, true)        // B approved
	ra := decide(a, false) // A applied, denied
	callA := call(ra.Servers["srv"])
	stale := waitPending(t, e, 1)[0] // a call to A waits in the queue

	// Another project applies a server of the same name; it waits behind A.
	doneO := applyAsync(t.TempDir(), b)
	time.Sleep(100 * time.Millisecond)

	// B is applied again (remembered, so apply does not ask), its approval
	// is revoked, and a call to B waits behind the others.
	rb := e.apply(b)
	if err := e.client.Revoke(rb.Profile, "srv"); err != nil {
		t.Fatal(err)
	}
	callB := call(rb.Servers["srv"])
	deadline := time.Now().Add(10 * time.Second)
	for {
		state, next := status(rb)
		if state == "waiting for approval" {
			if strings.Contains(next, stale.ID) || !strings.Contains(next, "keyhole approvals list") {
				t.Fatalf("B behind the stale request %s: %s", stale.ID, next)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("B never waited: %s: %s", state, next)
		}
		time.Sleep(20 * time.Millisecond)
	}

	deny := func(id string) {
		t.Helper()
		if err := e.client.Deny(id); err != nil {
			t.Fatal(err)
		}
	}
	deny(stale.ID)
	for done := false; !done; {
		p := waitPending(t, e, 1)[0]
		if p.ID == stale.ID {
			time.Sleep(10 * time.Millisecond)
			continue
		}
		state, next := status(rb)
		switch {
		case p.Request.Profile != rb.Profile:
			if state != "waiting for approval" || strings.Contains(next, p.ID) || !strings.Contains(next, "keyhole approvals list") {
				t.Fatalf("other profile's request %s: %s: %s", p.ID, state, next)
			}
		case state != "waiting for approval" || !strings.Contains(next, "keyhole approve "+p.ID):
			t.Fatalf("current request %s not offered: %s: %s", p.ID, state, next)
		default:
			done = true
		}
		deny(p.ID)
		if p.Request.Profile != rb.Profile {
			if res := <-doneO; res.err != nil {
				t.Fatal(res.err)
			}
			doneO = nil
		}
	}
	if doneO != nil {
		deny(waitPending(t, e, 1)[0].ID)
		if res := <-doneO; res.err != nil {
			t.Fatal(res.err)
		}
	}
	for _, c := range []<-chan error{callA, callB} {
		if err := <-c; err == nil {
			t.Fatal("a denied call succeeded")
		}
	}
}
