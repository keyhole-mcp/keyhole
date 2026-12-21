package backend_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/keyhole-mcp/keyhole/internal/approval"
	"github.com/keyhole-mcp/keyhole/internal/backend"
)

func TestStateRecordsResolveFailure(t *testing.T) {
	e := newEnv(t, time.Minute)
	d := e.def("p1", "srv", false)
	d.Spec.Env = map[string]string{"K": "${keyring:nope}"}
	if _, err := e.m.Acquire(context.Background(), d, backend.Listener{}); err == nil {
		t.Fatal("want failure")
	}
	st := e.m.State(d.Key)
	if st.Failure == nil || !strings.Contains(st.Failure.Message, "keyring:nope") || !st.Failure.At.Equal(e.clk.Now()) {
		t.Fatalf("state %+v", st)
	}
	if strings.Contains(st.Failure.Message, "s3cret") || st.Backoff != 0 {
		t.Fatalf("state %+v", st)
	}
}

func TestStateRecordsConnectFailureWithBackoff(t *testing.T) {
	e := newEnv(t, time.Minute)
	e.failN.Store(1)
	d := e.def("p1", "srv", false)
	if _, err := e.m.Acquire(context.Background(), d, backend.Listener{}); err == nil {
		t.Fatal("want failure")
	}
	st := e.m.State(d.Key)
	if st.Failure == nil || !strings.Contains(st.Failure.Message, "boom") || st.Backoff != time.Second || st.Running {
		t.Fatalf("state %+v", st)
	}
	e.clk.Advance(400 * time.Millisecond)
	if st := e.m.State(d.Key); st.Backoff != 600*time.Millisecond {
		t.Fatalf("backoff after 400ms: %v", st.Backoff)
	}
	e.clk.Advance(time.Second)
	if st := e.m.State(d.Key); st.Backoff != 0 || st.Failure == nil {
		t.Fatalf("after the backoff: %+v", st)
	}
}

func TestStateIgnoresGateDenial(t *testing.T) {
	e := newEnv(t, time.Minute)
	e.appr.SetAnswer(false)
	d := e.def("p1", "srv", false)
	if _, err := e.m.Acquire(context.Background(), d, backend.Listener{}); err == nil {
		t.Fatal("want denial")
	}
	if st := e.m.State(d.Key); st.Failure != nil {
		t.Fatalf("denial recorded as failure: %+v", st)
	}
}

func TestStateClearedOnSuccess(t *testing.T) {
	e := newEnv(t, time.Minute)
	e.failN.Store(1)
	d := e.def("p1", "srv", false)
	_, _ = e.m.Acquire(context.Background(), d, backend.Listener{})
	if _, err := e.m.Acquire(context.Background(), d, backend.Listener{}); err != nil {
		t.Fatal(err)
	}
	e.m.Release(d.Key)
	st := e.m.State(d.Key)
	if st.Failure != nil || !st.Running || st.Backoff != 0 || !st.LastUsed.Equal(e.clk.Now()) {
		t.Fatalf("state %+v", st)
	}
}

func crash(t *testing.T, b *backend.Backend) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := b.Session().CallTool(ctx, &mcp.CallToolParams{Name: "crash"}); err == nil {
		t.Fatal("crash returned no error")
	}
}

func TestStateRecordsCrash(t *testing.T) {
	e := newEnv(t, time.Minute)
	d := e.def("p1", "srv", false)
	b, err := e.m.Acquire(context.Background(), d, backend.Listener{})
	if err != nil {
		t.Fatal(err)
	}
	crash(t, b)
	e.m.Release(d.Key)
	waitStopped(t, e.m)
	waitFor(t, func() bool { return e.m.State(d.Key).Failure != nil })
	st := e.m.State(d.Key)
	if !strings.Contains(st.Failure.Message, "srv exited unexpectedly") || st.Running || st.Backoff != time.Second {
		t.Fatalf("state %+v", st)
	}
}

func TestStateClearedOnStopServer(t *testing.T) {
	e := newEnv(t, time.Minute)
	e.failN.Store(1)
	d := e.def("p1", "srv", false)
	_, _ = e.m.Acquire(context.Background(), d, backend.Listener{})
	e.m.StopServer(d.Key)
	if st := e.m.State(d.Key); st != (backend.ServerState{}) {
		t.Fatalf("after stop: %+v", st)
	}
}

func TestStateSharedReportsSlot(t *testing.T) {
	e := newEnv(t, time.Minute)
	d1, d2 := e.def("p1", "srv", true), e.def("p2", "srv", true)
	d1.Spec.Cwd, d2.Spec.Cwd = "/tmp", "/tmp"
	b, err := e.m.Acquire(context.Background(), d1, backend.Listener{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.m.Acquire(context.Background(), d2, backend.Listener{}); err != nil {
		t.Fatal(err)
	}
	if st := e.m.State(d2.Key); !st.Shared || !st.Running {
		t.Fatalf("p2 state %+v", st)
	}
	crash(t, b)
	for _, k := range []backend.Key{d1.Key, d2.Key} {
		waitFor(t, func() bool { return e.m.State(k).Failure != nil })
		if st := e.m.State(k); st.Running || st.Backoff != time.Second {
			t.Fatalf("%v state %+v", k, st)
		}
	}
}

func TestStateIgnoresOtherGateErrors(t *testing.T) {
	e := newEnv(t, time.Minute)
	e.appr.SetErr(approval.ErrNoGUI)
	d := e.def("p1", "srv", false)
	if _, err := e.m.Acquire(context.Background(), d, backend.Listener{}); !errors.Is(err, approval.ErrNoGUI) {
		t.Fatalf("err = %v", err)
	}
	if st := e.m.State(d.Key); st.Failure != nil {
		t.Fatalf("gate error recorded as failure: %+v", st)
	}
}

func TestStateSharedCrashNamesEachProfilesServer(t *testing.T) {
	e := newEnv(t, time.Minute)
	d1, d2 := e.def("p1", "db", true), e.def("p2", "database", true)
	d1.Spec.Cwd, d2.Spec.Cwd = "/tmp", "/tmp"
	b, err := e.m.Acquire(context.Background(), d1, backend.Listener{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.m.Acquire(context.Background(), d2, backend.Listener{}); err != nil {
		t.Fatal(err)
	}
	crash(t, b)
	waitFor(t, func() bool { return e.m.State(d2.Key).Failure != nil })
	if msg := e.m.State(d2.Key).Failure.Message; !strings.Contains(msg, "database") || strings.Contains(msg, "db ") {
		t.Fatalf("p2 sees %q", msg)
	}
}

func TestStateSharedRestartClearsCrashForAll(t *testing.T) {
	e := newEnv(t, time.Minute)
	d1, d2 := e.def("p1", "srv", true), e.def("p2", "srv", true)
	d1.Spec.Cwd, d2.Spec.Cwd = "/tmp", "/tmp"
	b, err := e.m.Acquire(context.Background(), d1, backend.Listener{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.m.Acquire(context.Background(), d2, backend.Listener{}); err != nil {
		t.Fatal(err)
	}
	crash(t, b)
	waitFor(t, func() bool { return e.m.State(d2.Key).Failure != nil })
	if _, err := e.m.Acquire(context.Background(), d1, backend.Listener{}); err != nil {
		t.Fatal(err)
	}
	if st := e.m.State(d2.Key); st.Failure != nil || !st.Running {
		t.Fatalf("p2 after p1 restarted the shared backend: %+v", st)
	}
}

func TestStateDropsFailureOfStartStoppedMeanwhile(t *testing.T) {
	for _, tc := range []struct {
		name string
		stop func(m *backend.Manager, k backend.Key)
	}{
		{"server", func(m *backend.Manager, k backend.Key) { m.StopServer(k) }},
		{"profile", func(m *backend.Manager, k backend.Key) { m.StopProfile(k.Profile) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, time.Minute)
			e.failN.Store(1)
			d := e.def("p1", "srv", false)
			stop := func() { tc.stop(e.m, d.Key) }
			e.onConn.Store(&stop)
			if _, err := e.m.Acquire(context.Background(), d, backend.Listener{}); err == nil {
				t.Fatal("want failure")
			}
			if st := e.m.State(d.Key); st.Failure != nil {
				t.Fatalf("failure of a start stopped meanwhile recorded: %+v", st)
			}
		})
	}
}

func TestStateKeepsFailureWhenOtherServerStopped(t *testing.T) {
	e := newEnv(t, time.Minute)
	e.failN.Store(1)
	d := e.def("p1", "srv", false)
	stop := func() { e.m.StopServer(backend.Key{Profile: "p1", Server: "other"}) }
	e.onConn.Store(&stop)
	if _, err := e.m.Acquire(context.Background(), d, backend.Listener{}); err == nil {
		t.Fatal("want failure")
	}
	if st := e.m.State(d.Key); st.Failure == nil {
		t.Fatalf("failure dropped by another server's stop: %+v", st)
	}
}
