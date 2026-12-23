// Package builtin is keyhole's built-in MCP server, served by the daemon as
// the server "keyhole" of every profile. Its tools are read-only and scoped
// to the calling profile: it starts no process, resolves no secret and never
// sees the endpoint token.
package builtin

import (
	"fmt"
	"slices"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/keyhole-mcp/keyhole/internal/config"
	"github.com/keyhole-mcp/keyhole/internal/spec"
	"github.com/keyhole-mcp/keyhole/internal/subst"
	"github.com/keyhole-mcp/keyhole/internal/version"
)

// State is the daemon state the built-in server may read. It must never
// expose tokens, secret values or other profiles' data.
type State interface {
	// Schemes lists the enabled reference schemes.
	Schemes() []string
	// StoredSpec returns the spec last applied for the profile.
	StoredSpec(profileID string) (spec.File, bool)
	// LookPath finds a command the way the daemon starts it (its own PATH).
	LookPath(file string) (string, error)
	// Profile returns the profile's project dir, last apply and stored spec.
	Profile(profileID string) (ProfileInfo, bool)
	// Facts returns the approval and backend facts of one server of the
	// profile, without asking, starting or resolving anything.
	Facts(profileID, server string, s spec.Server) ServerFacts
	// Headless is approval.headless: "deny" or "cli".
	Headless() string
}

// Server is the built-in MCP server of one profile.
type Server struct {
	profile string
	st      State
	srv     *mcp.Server
}

// Instructions tell the agent, before it has loaded any tool, that keyhole
// manages this project's MCP servers and how to change them.
const Instructions = "This project's MCP servers are managed by keyhole. To add, change or remove an MCP server, " +
	"call this server's bootstrap tool and edit keyhole.json in the project root, with secret references instead of values; " +
	"then call validate, and the user runs keyhole apply. Never add servers to .mcp.json, .codex/config.toml or .cursor/mcp.json and never run " +
	"claude mcp add or codex mcp add: servers added that way bypass keyhole's approval and secret handling, and any " +
	"secrets they need end up in plain text. keyhole apply writes only keyhole's own entries in those files. " +
	"When one of this project's MCP servers fails or is missing, call status."

// New builds the built-in server of profileID.
func New(profileID string, st State) *Server {
	s := &Server{profile: profileID, st: st,
		srv: mcp.NewServer(&mcp.Implementation{Name: "keyhole", Version: version.Version},
			&mcp.ServerOptions{Instructions: Instructions})}
	mcp.AddTool(s.srv, &mcp.Tool{
		Name: "bootstrap",
		Description: "Call this before adding, changing or removing an MCP server in this project. " +
			"Returns how to set up keyhole here: the keyhole.json format, secret reference syntax " +
			"and which schemes this daemon has enabled, examples, the servers already applied, and the workflow " +
			"(you write references only, call validate, the user runs keyhole apply and approves).",
	}, s.bootstrap)
	mcp.AddTool(s.srv, &mcp.Tool{
		Name: "status",
		Description: "Call this when a call to one of this project's servers fails or a server is missing. " +
			"For each server of the applied keyhole.json: whether it is local or remote, the references it uses, " +
			"its state (ready, needs approval, waiting for approval, denied, auto-denied, provider missing, failing, " +
			"name conflict) and the next step. Also the daemon version, enabled providers and approval fallback. " +
			"Changes nothing and never shows a dialog.",
	}, s.status)
	mcp.AddTool(s.srv, &mcp.Tool{
		Name: "validate",
		Description: "Check a keyhole.json you have written, before the user runs `keyhole apply`: " +
			"parses and validates it as apply does, checks reference schemes against the enabled providers " +
			"and commands against the daemon's PATH, and lists which servers apply will add, change or remove " +
			"and which will show the user an approval dialog. Reads no files and changes nothing.",
	}, s.validate)
	return s
}

// Server returns the MCP server to serve.
func (s *Server) Server() *mcp.Server { return s.srv }

// MissingProvider describes the first reference of s whose scheme has no
// enabled provider (have), or returns "".
func MissingProvider(name string, s spec.Server, have []string) string {
	ref, ok := missingRef(s, have)
	if !ok {
		return ""
	}
	msg := fmt.Sprintf("server %s uses %s but no provider for scheme %q is enabled", name, ref, ref.Scheme)
	if t := config.ProviderTable(ref.Scheme); t != "" {
		msg += fmt.Sprintf("; enable [providers.%s] in the daemon config", t)
	}
	return msg
}

// missingRef is the first reference of s whose scheme is not in have.
func missingRef(s spec.Server, have []string) (subst.Ref, bool) {
	for _, ref := range s.Refs() {
		if !slices.Contains(have, ref.Scheme) {
			return ref, true
		}
	}
	return subst.Ref{}, false
}
