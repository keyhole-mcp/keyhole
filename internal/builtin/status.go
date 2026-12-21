package builtin

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/keyhole-mcp/keyhole/internal/approval"
	"github.com/keyhole-mcp/keyhole/internal/backend"
	"github.com/keyhole-mcp/keyhole/internal/config"
	"github.com/keyhole-mcp/keyhole/internal/spec"
	"github.com/keyhole-mcp/keyhole/internal/version"
)

// ProfileInfo is what status shows about the calling profile.
type ProfileInfo struct {
	ProjectDir string
	Applied    time.Time // when the spec was last applied
	Spec       spec.File // the stored spec, a user server named keyhole included
}

// ServerFacts are the daemon's raw facts about one server of the profile.
type ServerFacts struct {
	RequestErr    string // building the approval request failed (e.g. command not found)
	NotFound      bool   // RequestErr is a bare command not found on the daemon's PATH
	NeedsApproval bool
	Gate          approval.GateState
	PendingID     string // CLI-queue id while waiting for `keyhole approve`, else ""
	Backend       backend.ServerState
}

// Server states reported by status.
const (
	StateReady         = "ready"
	StateNeedsApproval = "needs approval"
	StateWaiting       = "waiting for approval"
	StateDenied        = "denied"
	StateAutoDenied    = "auto-denied"
	StateNoProvider    = "provider missing"
	StateFailing       = "failing"
	StateNameConflict  = "name conflict"
)

// StatusOutput is the structured result of the status tool.
type StatusOutput struct {
	Version    string         `json:"version"`
	Providers  []Provider     `json:"providers" jsonschema:"enabled reference schemes and the config table of each"`
	Headless   string         `json:"headless" jsonschema:"approval.headless: what happens when no approval dialog can be shown (deny or cli)"`
	ProjectDir string         `json:"projectDir"`
	Applied    time.Time      `json:"applied" jsonschema:"when keyhole.json was last applied; later edits are not visible until keyhole apply"`
	Servers    []ServerStatus `json:"servers"`
	Note       string         `json:"note" jsonschema:"status shows the applied keyhole.json"`

	HeadlessMeaning string `json:"headlessMeaning" jsonschema:"what approval.headless means for a request without a GUI"`
	Next            string `json:"next,omitempty" jsonschema:"what to do next when the project has no servers"`
}

const statusNote = "Changes to keyhole.json take effect only after the user runs keyhole apply; status shows the applied spec."

// Provider is an enabled reference scheme and its config table.
type Provider struct {
	Scheme string `json:"scheme"`
	Table  string `json:"table"`
}

// ServerStatus is one server's state and the next step.
type ServerStatus struct {
	Name       string     `json:"name"`
	Kind       string     `json:"kind" jsonschema:"local or remote"`
	Shared     bool       `json:"shared"`
	Refs       []string   `json:"refs" jsonschema:"the secret references it uses, as written in keyhole.json"`
	State      string     `json:"state"`
	Message    string     `json:"message,omitempty"`
	Next       string     `json:"next,omitempty" jsonschema:"what to do next"`
	At         *time.Time `json:"at,omitempty" jsonschema:"when the failure happened"`
	Backoff    string     `json:"backoff,omitempty" jsonschema:"how long the next call waits before starting the server"`
	Running    bool       `json:"running"`
	LastUsed   *time.Time `json:"lastUsed,omitempty"`
	Denials    int        `json:"denials"`
	MaxDenials int        `json:"maxDenials"`
}

func (s *Server) status(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, StatusOutput, error) {
	p, ok := s.st.Profile(s.profile)
	if !ok {
		return nil, StatusOutput{}, errors.New("this project has no applied keyhole profile; the user runs keyhole apply in the project")
	}
	have := s.st.Schemes()
	out := StatusOutput{Version: version.Version, Providers: []Provider{}, Headless: s.st.Headless(),
		ProjectDir: p.ProjectDir, Applied: p.Applied, Servers: []ServerStatus{}, Note: statusNote}
	out.HeadlessMeaning = headlessMeaning(out.Headless)
	if len(p.Spec.MCPServers) == 0 {
		out.Next = "no servers besides this one; call bootstrap to set some up."
	}
	for _, sc := range have {
		out.Providers = append(out.Providers, Provider{Scheme: sc, Table: config.ProviderTable(sc)})
	}
	names := make([]string, 0, len(p.Spec.MCPServers))
	for n := range p.Spec.MCPServers {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		sv := p.Spec.MCPServers[n]
		var f ServerFacts
		if n != spec.ReservedName {
			f = s.st.Facts(s.profile, n, sv)
		}
		out.Servers = append(out.Servers, serverStatus(n, sv, f, have, out.Headless))
	}
	return statusText(out), out, nil
}

func serverStatus(name string, sv spec.Server, f ServerFacts, have []string, headless string) ServerStatus {
	st := ServerStatus{Name: name, Kind: "remote", Shared: sv.Shared, Refs: []string{},
		Running: f.Backend.Running, Denials: f.Gate.Denials, MaxDenials: f.Gate.MaxDenials}
	if k, _ := sv.Kind(); k == "stdio" {
		st.Kind = "local"
	}
	for _, r := range sv.Refs() {
		st.Refs = append(st.Refs, r.String())
	}
	if !f.Backend.LastUsed.IsZero() {
		t := f.Backend.LastUsed
		st.LastUsed = &t
	}
	st.State, st.Message, st.Next = deriveState(name, sv, f, have, headless)
	if st.State == StateFailing && f.Backend.Failure != nil && f.RequestErr == "" {
		t := f.Backend.Failure.At
		st.At = &t
		if f.Backend.Backoff > 0 {
			st.Backoff = ceilSecond(f.Backend.Backoff).String()
		}
	}
	return st
}

// deriveState picks the first matching state, in order of what blocks the
// server most directly.
func deriveState(name string, sv spec.Server, f ServerFacts, have []string, headless string) (state, message, next string) {
	g := f.Gate
	switch {
	case name == spec.ReservedName:
		return StateNameConflict, "this user server has the name reserved for keyhole's built-in server, so it is not served",
			"the user renames it in keyhole.json and runs keyhole apply"
	case MissingProvider(name, sv, have) != "":
		ref, _ := missingRef(sv, have)
		return StateNoProvider, MissingProvider(name, sv, have),
			fmt.Sprintf("the user enables [providers.%s] in the keyhole daemon config and restarts the daemon", config.ProviderTable(ref.Scheme))
	case f.RequestErr != "" && f.NotFound:
		return StateFailing, f.RequestErr,
			"the daemon cannot start this command; a bare command name is looked up on the daemon's PATH (the installed service uses the PATH saved by keyhole service install, a daemon started with keyhole daemon uses the PATH it was started with, and either can differ from your shell's): use an absolute command in keyhole.json, or the user, from a shell whose PATH has it, runs keyhole service install again or restarts keyhole daemon"
	case f.RequestErr != "":
		return StateFailing, f.RequestErr,
			"the daemon cannot use this command: check that the path in keyhole.json exists and is an executable file the user can read"
	case g.InFlight && f.PendingID != "":
		return StateWaiting, "an approval request is waiting in the CLI queue",
			fmt.Sprintf("ask the user to run keyhole approve %s (or keyhole deny %s) in a terminal", f.PendingID, f.PendingID)
	case g.InFlight && headless == "cli":
		return StateWaiting, "an approval dialog is open, or the request waits in the CLI queue behind an earlier one",
			"ask the user to answer the approval dialog or, without a GUI, to run keyhole approvals list in a terminal and approve or deny the pending requests"
	case g.InFlight:
		return StateWaiting, "an approval dialog is open", "ask the user to answer the approval dialog"
	case g.AutoDenied:
		return StateAutoDenied, fmt.Sprintf("denied %d of %d times; keyhole no longer asks", max(g.Denials, g.PairDenials), g.MaxDenials),
			fmt.Sprintf("if the user wants this server, they run keyhole approvals revoke %s in the project, which clears the denials; the next call then asks again", name)
	case g.Denials > 0 && !g.Approved:
		return StateDenied, fmt.Sprintf("the user denied it %d of %d times for the current spec", g.Denials, g.MaxDenials),
			"calling it again shows the user a new approval dialog, so ask the user before calling it again"
	case f.Backend.Failure != nil:
		next := "fix what the message names (a missing secret: the user stores it; a crash: see the server's own output in the daemon log), then call it again"
		if f.Backend.Backoff > 0 {
			next += fmt.Sprintf("; the next call waits up to %s before starting it", ceilSecond(f.Backend.Backoff))
		}
		return StateFailing, f.Backend.Failure.Message, next
	case f.NeedsApproval && !g.Approved && g.NoGUI:
		return StateNeedsApproval, g.LastError,
			`no approval dialog can be shown, so every call is denied; the user runs keyhole from a desktop session (on Linux: systemctl --user import-environment DISPLAY WAYLAND_DISPLAY XAUTHORITY, and zenity or kdialog installed), or sets approval.headless = "cli" in the keyhole config and restarts the daemon`
	case f.NeedsApproval && !g.Approved && g.TimedOut && headless == "cli":
		return StateNeedsApproval, g.LastError,
			"nobody answered the last approval request in time; the next call asks again, as a dialog, or, where none can be shown, as a pending request: tell the user first, so they answer the dialog or, while the call waits, run keyhole approvals list and keyhole approve <id> in a terminal"
	case f.NeedsApproval && !g.Approved && g.TimedOut:
		return StateNeedsApproval, g.LastError,
			"nobody answered the last approval dialog in time; the next call shows it again, so tell the user to watch for it"
	case f.NeedsApproval && !g.Approved && g.LastError != "":
		return StateNeedsApproval, g.LastError,
			"the last approval request failed without an answer; the next call tries again and may fail the same way, so tell the user what the message says (the daemon log has details)"
	case f.NeedsApproval && !g.Approved:
		return StateNeedsApproval, "not approved since the daemon started",
			"the next call shows the user an approval dialog; tell the user to expect it"
	}
	return StateReady, "", ""
}

func ceilSecond(d time.Duration) time.Duration {
	return (d + time.Second - 1).Truncate(time.Second)
}

func statusText(out StatusOutput) *mcp.CallToolResult {
	var b strings.Builder
	fmt.Fprintf(&b, "keyhole %s, project %s, keyhole.json last applied %s.\n", out.Version, out.ProjectDir, out.Applied.Format(time.RFC3339))
	fmt.Fprintf(&b, "%s\n", out.Note)
	var ps []string
	for _, p := range out.Providers {
		ps = append(ps, fmt.Sprintf("%s ([providers.%s])", p.Scheme, p.Table))
	}
	fmt.Fprintf(&b, "Enabled reference schemes: %s.\n", orNone(strings.Join(ps, ", ")))
	fmt.Fprintf(&b, "Approvals: a dialog first; without a GUI, approval.headless = %q (%s).\n", out.Headless, out.HeadlessMeaning)
	if out.Next != "" {
		fmt.Fprintf(&b, "Next: %s\n", out.Next)
	}
	for _, s := range out.Servers {
		fmt.Fprintf(&b, "\n%s (%s", s.Name, s.Kind)
		if s.Shared {
			b.WriteString(", shared")
		}
		fmt.Fprintf(&b, "): %s\n", s.State)
		if s.Message != "" {
			fmt.Fprintf(&b, "  %s\n", s.Message)
		}
		if s.At != nil {
			fmt.Fprintf(&b, "  at %s\n", s.At.Format(time.RFC3339))
		}
		if s.Next != "" {
			fmt.Fprintf(&b, "  Next: %s\n", s.Next)
		}
		if len(s.Refs) > 0 {
			fmt.Fprintf(&b, "  references: %s\n", strings.Join(s.Refs, ", "))
		}
		if s.LastUsed != nil {
			fmt.Fprintf(&b, "  running: %v, last used %s\n", s.Running, s.LastUsed.Format(time.RFC3339))
		}
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: b.String()}}}
}

func headlessMeaning(h string) string {
	if h == "cli" {
		return "requests wait for keyhole approve or keyhole deny in a terminal"
	}
	return "requests are denied"
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}
