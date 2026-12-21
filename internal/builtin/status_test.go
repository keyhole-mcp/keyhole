package builtin

import (
	"strings"
	"testing"
	"time"

	"github.com/keyhole-mcp/keyhole/internal/approval"
	"github.com/keyhole-mcp/keyhole/internal/backend"
	"github.com/keyhole-mcp/keyhole/internal/spec"
)

var applied = time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)

// statusFake has one applied server "s" with the given spec and facts.
func statusFake(s spec.Server, f ServerFacts) *fakeState {
	st := newFake()
	st.headless = "cli"
	st.profile = &ProfileInfo{ProjectDir: "/home/u/proj", Applied: applied,
		Spec: spec.File{MCPServers: map[string]spec.Server{"s": s}}}
	st.facts = map[string]ServerFacts{"s": f}
	return st
}

func status(t *testing.T, st State) (StatusOutput, string) {
	t.Helper()
	res := call(t, st, "status", map[string]any{})
	if res.IsError {
		t.Fatalf("tool error: %s", text(res))
	}
	return structured[StatusOutput](t, res), text(res)
}

// one returns the single server's status and checks its state and next step.
func one(t *testing.T, st State, state, next string) ServerStatus {
	t.Helper()
	out, txt := status(t, st)
	if len(out.Servers) != 1 {
		t.Fatalf("servers = %+v", out.Servers)
	}
	s := out.Servers[0]
	if s.State != state || !strings.Contains(s.Next, next) {
		t.Fatalf("got state %q next %q, want %q with %q", s.State, s.Next, state, next)
	}
	if !strings.Contains(txt, state) {
		t.Errorf("text lacks the state %q:\n%s", state, txt)
	}
	return s
}

var (
	local   = spec.Server{Command: "x", Env: map[string]string{"T": "${keyring:t}"}}
	remote  = spec.Server{URL: "https://r.example/mcp"}
	approve = ServerFacts{NeedsApproval: true, Gate: approval.GateState{Approved: true, MaxDenials: 3}}
)

func TestStatusReady(t *testing.T) {
	f := approve
	used := applied.Add(time.Hour)
	f.Backend = backend.ServerState{Running: true, LastUsed: used}
	s := one(t, statusFake(local, f), "ready", "")
	if !s.Running || s.LastUsed == nil || !s.LastUsed.Equal(used) || s.Kind != "local" || strings.Join(s.Refs, ",") != "${keyring:t}" {
		t.Fatalf("%+v", s)
	}
	s = one(t, statusFake(remote, ServerFacts{}), "ready", "")
	if s.Kind != "remote" || s.LastUsed != nil {
		t.Fatalf("%+v", s)
	}
}

func TestStatusNeedsApproval(t *testing.T) {
	one(t, statusFake(local, ServerFacts{NeedsApproval: true, Gate: approval.GateState{MaxDenials: 3}}),
		"needs approval", "approval dialog")
}

func TestStatusWaitingForApproval(t *testing.T) {
	f := ServerFacts{NeedsApproval: true, Gate: approval.GateState{InFlight: true, MaxDenials: 3}}
	st := statusFake(local, f)
	st.headless = "deny"
	if s := one(t, st, "waiting for approval", "answer the approval dialog"); strings.Contains(s.Next, "keyhole approvals list") {
		t.Fatalf("deny mode points to the CLI queue: %q", s.Next)
	}
	// In cli mode without a pending id of its own, the request is either
	// shown in a dialog or waits behind another request in the CLI queue.
	s := one(t, statusFake(local, f), "waiting for approval", "keyhole approvals list")
	if !strings.Contains(s.Next, "approval dialog") || !strings.Contains(s.Message, "CLI queue") {
		t.Fatalf("%+v", s)
	}
	f.PendingID = "ab12"
	one(t, statusFake(local, f), "waiting for approval", "keyhole approve ab12")
}

func TestStatusDenied(t *testing.T) {
	f := ServerFacts{NeedsApproval: true, Gate: approval.GateState{Denials: 1, MaxDenials: 3}}
	s := one(t, statusFake(local, f), "denied", "ask the user before calling it again")
	if s.Denials != 1 || s.MaxDenials != 3 || !strings.Contains(s.Message, "1 of 3") {
		t.Fatalf("%+v", s)
	}
}

func TestStatusAutoDenied(t *testing.T) {
	f := ServerFacts{NeedsApproval: true, Gate: approval.GateState{Denials: 3, MaxDenials: 3, AutoDenied: true}}
	one(t, statusFake(local, f), "auto-denied", "keyhole approvals revoke s")
}

func TestStatusProviderMissing(t *testing.T) {
	s := spec.Server{Command: "x", Env: map[string]string{"T": "${op://V/I/f}"}}
	one(t, statusFake(s, approve), "provider missing", "[providers.onepassword]")
}

func TestStatusFailing(t *testing.T) {
	at := applied.Add(time.Minute)
	f := approve
	f.Backend = backend.ServerState{Failure: &backend.Failure{Message: "server s: resolve: keyring:t not found", At: at}, Backoff: 3200 * time.Millisecond}
	s := one(t, statusFake(local, f), "failing", "the next call waits up to 4s")
	if s.Message != f.Backend.Failure.Message || s.At == nil || !s.At.Equal(at) || s.Backoff != "4s" {
		t.Fatalf("%+v", s)
	}
	f.Backend.Backoff = 0
	s = one(t, statusFake(local, f), "failing", "")
	if strings.Contains(s.Next, "waits") {
		t.Fatalf("next mentions a wait without backoff: %q", s.Next)
	}
}

func TestStatusRequestError(t *testing.T) {
	f := ServerFacts{RequestErr: `server "s": command "x" not found`, NotFound: true}
	s := one(t, statusFake(local, f), "failing", "PATH")
	if s.Message != f.RequestErr {
		t.Fatalf("%+v", s)
	}
}

func TestStatusNameConflict(t *testing.T) {
	st := statusFake(local, approve)
	st.profile.Spec.MCPServers[spec.ReservedName] = spec.Server{Command: "y"}
	out, _ := status(t, st)
	var found bool
	for _, s := range out.Servers {
		if s.Name == spec.ReservedName {
			found = true
			if s.State != "name conflict" || !strings.Contains(s.Next, "rename") {
				t.Fatalf("%+v", s)
			}
		}
	}
	if !found {
		t.Fatalf("no entry for the user's keyhole server: %+v", out.Servers)
	}
}

func TestStatusNoProfile(t *testing.T) {
	res := call(t, newFake(), "status", map[string]any{})
	if !res.IsError || !strings.Contains(text(res), "keyhole apply") {
		t.Fatalf("IsError=%v %q", res.IsError, text(res))
	}
}

func TestStatusDaemonFacts(t *testing.T) {
	out, txt := status(t, statusFake(local, approve))
	if out.Headless != "cli" || out.ProjectDir != "/home/u/proj" || !out.Applied.Equal(applied) || out.Version == "" {
		t.Fatalf("%+v", out)
	}
	if len(out.Providers) != 1 || out.Providers[0] != (Provider{Scheme: "keyring", Table: "keyring"}) {
		t.Fatalf("providers = %+v", out.Providers)
	}
	if !strings.Contains(txt, "keyhole apply") || !strings.Contains(txt, "keyhole.json") {
		t.Errorf("text lacks the apply reminder:\n%s", txt)
	}
}

func TestStatusNoGUIHeadlessDeny(t *testing.T) {
	f := ServerFacts{NeedsApproval: true, Gate: approval.GateState{MaxDenials: 3, NoGUI: true, LastError: "no GUI available for approval"}}
	s := one(t, statusFake(local, f), "needs approval", `approval.headless = "cli"`)
	if !strings.Contains(s.Next, "DISPLAY") || strings.Contains(s.Next, "the next call shows the user an approval dialog") || s.Message != f.Gate.LastError {
		t.Fatalf("%+v", s)
	}
}

func TestStatusDialogTimedOut(t *testing.T) {
	f := ServerFacts{NeedsApproval: true, Gate: approval.GateState{MaxDenials: 3, TimedOut: true, LastError: "approval timed out after 1m0s"}}
	st := statusFake(local, f)
	st.headless = "deny"
	one(t, st, "needs approval", "nobody answered")
}

func TestStatusAutoDeniedCountsVariants(t *testing.T) {
	f := ServerFacts{NeedsApproval: true, Gate: approval.GateState{PairDenials: 3, MaxDenials: 3, AutoDenied: true}}
	s := one(t, statusFake(local, f), "auto-denied", "keyhole approvals revoke s")
	if !strings.Contains(s.Message, "3 of 3") {
		t.Fatalf("%+v", s)
	}
}

func TestStatusRequestErrorNotOnPath(t *testing.T) {
	f := ServerFacts{RequestErr: `server "s": open /opt/x: permission denied`}
	s := one(t, statusFake(spec.Server{Command: "/opt/x"}, f), "failing", "")
	if strings.Contains(s.Next, "PATH") {
		t.Fatalf("next blames PATH for an absolute command: %q", s.Next)
	}
}

func TestStatusRequestErrorBareCommand(t *testing.T) {
	f := ServerFacts{RequestErr: `server "s": exec: "npx": executable file not found in $PATH`, NotFound: true}
	s := one(t, statusFake(spec.Server{Command: "npx"}, f), "failing", "")
	for _, w := range []string{"daemon's PATH", "keyhole service install", "restarts keyhole daemon"} {
		if !strings.Contains(s.Next, w) {
			t.Errorf("next %q does not mention %q", s.Next, w)
		}
	}
}

func TestStatusOtherGateError(t *testing.T) {
	f := ServerFacts{NeedsApproval: true, Gate: approval.GateState{MaxDenials: 3, LastError: "approver panicked"}}
	s := one(t, statusFake(local, f), "needs approval", "")
	if s.Message != "approver panicked" || strings.Contains(s.Next, "the next call shows the user an approval dialog") {
		t.Fatalf("%+v", s)
	}
}

func TestStatusTimeoutInCLIMode(t *testing.T) {
	f := ServerFacts{NeedsApproval: true, Gate: approval.GateState{MaxDenials: 3, TimedOut: true, LastError: "approval timed out after 1m0s"}}
	st := statusFake(local, f)
	st.headless = "cli"
	// cli mode still shows a dialog first and queues only without a GUI.
	s := one(t, st, "needs approval", "keyhole approve <id>")
	if !strings.Contains(s.Next, "dialog") || !strings.Contains(s.Next, "while the call waits") || strings.Contains(s.Next, "call it again, then") {
		t.Fatalf("next = %q", s.Next)
	}
}

// Clients that show only structuredContent must still get the apply
// reminder, what approval.headless means and, without servers, the hint.
func TestStatusStructuredHasGuidance(t *testing.T) {
	for _, h := range []string{"cli", "deny"} {
		st := statusFake(local, ServerFacts{})
		st.headless = h
		res := call(t, st, "status", map[string]any{})
		out := structured[map[string]any](t, res)
		note, _ := out["note"].(string)
		hm, _ := out["headlessMeaning"].(string)
		if !strings.Contains(note, "keyhole apply") || !strings.Contains(text(res), note) {
			t.Errorf("%s: note = %q", h, note)
		}
		if hm != headlessMeaning(h) || !strings.Contains(text(res), hm) {
			t.Errorf("%s: headlessMeaning = %q", h, hm)
		}
		if n, _ := out["next"].(string); n != "" {
			t.Errorf("%s: next with servers = %q", h, n)
		}
	}
	st := statusFake(local, ServerFacts{})
	st.profile.Spec = spec.File{MCPServers: map[string]spec.Server{}}
	st.facts = nil
	res := call(t, st, "status", map[string]any{})
	next, _ := structured[map[string]any](t, res)["next"].(string)
	if !strings.Contains(next, "bootstrap") || !strings.Contains(text(res), next) {
		t.Errorf("next without servers = %q", next)
	}
}

// A bare command that is found but cannot be read is not a PATH problem.
func TestStatusRequestErrorBareCommandFound(t *testing.T) {
	f := ServerFacts{RequestErr: `server "s": open /usr/bin/npx: permission denied`}
	s := one(t, statusFake(spec.Server{Command: "npx"}, f), "failing", "")
	if strings.Contains(s.Next, "PATH") || !strings.Contains(s.Next, "executable file") {
		t.Fatalf("next %q", s.Next)
	}
}
