package approval

import (
	"context"
	"testing"
	"time"
)

func TestGateStateInFlight(t *testing.T) {
	f := &Fake{Answer: true, Block: true}
	g := NewGate(f, cfg3, 300*time.Millisecond) // the blocked dialog times out
	r := mustReq(t, secretSpec(writeExe(t, "a")))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- g.Check(ctx, r) }()
	deadline := time.Now().Add(5 * time.Second)
	for !g.State(r).InFlight {
		if time.Now().After(deadline) {
			t.Fatal("never in flight")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	if err := <-done; err == nil {
		t.Fatal("cancelled check succeeded")
	}
	deadline = time.Now().Add(5 * time.Second)
	for g.State(r).InFlight {
		if time.Now().After(deadline) {
			t.Fatal("still in flight")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestGateStateDenials(t *testing.T) {
	f := &Fake{Answer: false}
	g := NewGate(f, cfg3, time.Second)
	r := mustReq(t, secretSpec(writeExe(t, "a")))
	_ = g.Check(context.Background(), r)
	if st := g.State(r); st.Denials != 1 || st.MaxDenials != 3 || st.AutoDenied || st.Approved {
		t.Fatalf("after one denial: %+v", st)
	}
	_ = g.Check(context.Background(), r)
	_ = g.Check(context.Background(), r)
	if st := g.State(r); st.Denials != 3 || !st.AutoDenied {
		t.Fatalf("after three denials: %+v", st)
	}
}

func TestGateStateApproved(t *testing.T) {
	g := NewGate(&Fake{Answer: true}, cfg3, time.Second)
	r := mustReq(t, secretSpec(writeExe(t, "a")))
	if st := g.State(r); st.Approved {
		t.Fatalf("approved before asking: %+v", st)
	}
	if err := g.Check(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	if st := g.State(r); !st.Approved || st.InFlight || st.Denials != 0 {
		t.Fatalf("%+v", st)
	}
}

func TestGateStateAfterRevoke(t *testing.T) {
	f := &Fake{Answer: false}
	g := NewGate(f, cfg3, time.Second)
	r := mustReq(t, secretSpec(writeExe(t, "a")))
	for i := 0; i < 3; i++ {
		_ = g.Check(context.Background(), r)
	}
	g.Revoke(r.Profile, r.Server)
	if st := g.State(r); st != (GateState{MaxDenials: 3}) {
		t.Fatalf("after revoke: %+v", st)
	}
}

func TestGateStateRemembersNoGUI(t *testing.T) {
	f := &Fake{Err: ErrNoGUI}
	g := NewGate(f, cfg3, time.Second)
	r := mustReq(t, secretSpec(writeExe(t, "a")))
	_ = g.Check(context.Background(), r)
	st := g.State(r)
	if !st.NoGUI || st.LastError == "" || st.Denials != 0 {
		t.Fatalf("after no GUI: %+v", st)
	}
	f.SetErr(nil)
	f.SetAnswer(true)
	if err := g.Check(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	if st := g.State(r); st.NoGUI || st.LastError != "" {
		t.Fatalf("after approval: %+v", st)
	}
}

func TestGateStateRemembersTimeout(t *testing.T) {
	g := NewGate(&Fake{Block: true}, cfg3, 50*time.Millisecond)
	r := mustReq(t, secretSpec(writeExe(t, "a")))
	_ = g.Check(context.Background(), r)
	if st := g.State(r); !st.TimedOut || st.LastError == "" {
		t.Fatalf("after timeout: %+v", st)
	}
}

func TestGateStateApprovedIsNotAutoDenied(t *testing.T) {
	f := &Fake{Answer: true}
	g := NewGate(f, cfg3, time.Second)
	r := mustReq(t, secretSpec(writeExe(t, "a")))
	if err := g.Check(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	// Three denials of another variant of the same server reach the pair limit.
	f.SetAnswer(false)
	r2 := r
	r2.SpecHash = "other"
	for i := 0; i < 3; i++ {
		_ = g.Check(context.Background(), r2)
	}
	if st := g.State(r); st.AutoDenied || !st.Approved {
		t.Fatalf("approved request: %+v", st)
	}
	if st := g.State(r2); !st.AutoDenied || st.PairDenials != 3 {
		t.Fatalf("denied variant: %+v", st)
	}
}
