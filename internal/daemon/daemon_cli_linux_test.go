//go:build linux

package daemon_test

import (
	"context"
	"testing"
	"time"

	"github.com/mahe-fi/keyhole/internal/control"
)

// noGUI makes the real GUI approver report ErrNoGUI: no display and no
// dialog tools on PATH, so no real dialog can appear.
func noGUI(t *testing.T, e *env) {
	t.Setenv("DISPLAY", "")
	t.Setenv("WAYLAND_DISPLAY", "")
	t.Setenv("PATH", t.TempDir())
	e.realApprover = true
}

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
