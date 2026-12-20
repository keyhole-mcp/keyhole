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
