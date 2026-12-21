package builtin

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/keyhole-mcp/keyhole/internal/profile"
	"github.com/keyhole-mcp/keyhole/internal/spec"
)

// MaxValidateInput is the largest keyhole.json validate accepts.
const MaxValidateInput = 1 << 20

// ValidateInput is the argument of the validate tool.
type ValidateInput struct {
	Spec string `json:"spec" jsonschema:"the full text of keyhole.json"`
}

// ValidateOutput is the structured result of the validate tool.
type ValidateOutput struct {
	OK        bool      `json:"ok" jsonschema:"keyhole apply would accept the file"`
	Errors    []string  `json:"errors" jsonschema:"why keyhole apply would reject the file"`
	Problems  []Problem `json:"problems" jsonschema:"servers apply accepts but that cannot start as written"`
	Added     []string  `json:"added"`
	Changed   []string  `json:"changed"`
	Removed   []string  `json:"removed"`
	Approvals []string  `json:"approvals" jsonschema:"added or changed servers for which apply shows the user an approval dialog"`
	Next      string    `json:"next" jsonschema:"what to do next"`
}

const (
	nextFix   = "fix keyhole.json and call validate again."
	nextApply = "the user runs keyhole apply in the project and answers any approval dialogs; you never handle secret values."
)

// Problem is one reason a server cannot start as written.
type Problem struct {
	Server  string `json:"server"`
	Message string `json:"message"`
}

func (s *Server) validate(_ context.Context, _ *mcp.CallToolRequest, in ValidateInput) (*mcp.CallToolResult, ValidateOutput, error) {
	if len(in.Spec) > MaxValidateInput {
		return nil, ValidateOutput{}, fmt.Errorf("keyhole.json is %d bytes; validate accepts at most 1 MiB", len(in.Spec))
	}
	out := ValidateOutput{Errors: []string{}, Problems: []Problem{}, Added: []string{}, Changed: []string{}, Removed: []string{}, Approvals: []string{}}
	f, err := spec.Parse([]byte(in.Spec))
	if err == nil {
		err = f.Validate()
	}
	if err != nil {
		out.Errors = append(out.Errors, err.Error())
		out.Next = nextFix
		return textResult(out), out, nil
	}
	out.OK = true
	out.Next = nextApply
	names := make([]string, 0, len(f.MCPServers))
	for n := range f.MCPServers {
		names = append(names, n)
	}
	sort.Strings(names)
	have := s.st.Schemes()
	broken := map[string]bool{} // apply reports these as errors and asks no approval
	for _, n := range names {
		sv := f.MCPServers[n]
		if msg := MissingProvider(n, sv, have); msg != "" {
			out.Problems = append(out.Problems, Problem{n, msg})
			broken[n] = true
		}
		if msg := s.checkCommand(sv); msg != "" {
			out.Problems = append(out.Problems, Problem{n, msg})
			broken[n] = true
		}
	}
	stored, _ := s.st.StoredSpec(s.profile)
	added, removed, changed := profile.Diff(stored, f)
	out.Added = append(out.Added, added...)
	out.Removed = append(out.Removed, removed...)
	out.Changed = append(out.Changed, changed...)
	for _, n := range names {
		if (slices.Contains(added, n) || slices.Contains(changed, n)) && f.MCPServers[n].NeedsApproval() && !broken[n] {
			out.Approvals = append(out.Approvals, n)
		}
	}
	return textResult(out), out, nil
}

// checkCommand looks up a local server's command as the daemon would start
// it. Relative paths with a separator depend on cwd at start and are not
// checked.
func (s *Server) checkCommand(sv spec.Server) string {
	if k, _ := sv.Kind(); k != "stdio" {
		return ""
	}
	c := sv.Command
	if strings.ContainsRune(c, filepath.Separator) && !filepath.IsAbs(c) {
		return ""
	}
	if _, err := s.st.LookPath(c); err != nil {
		if filepath.IsAbs(c) {
			return fmt.Sprintf("command %q not found or not executable", c)
		}
		return fmt.Sprintf("command %q is not on the daemon's PATH (the installed service uses the PATH saved by keyhole service install, a daemon started with keyhole daemon uses the PATH it was started with, and either can differ from your shell's); use an absolute path, or, from a shell whose PATH has it, run keyhole service install again or restart keyhole daemon", c)
	}
	return ""
}

func textResult(out ValidateOutput) *mcp.CallToolResult {
	var b strings.Builder
	if !out.OK {
		b.WriteString("keyhole apply would reject this keyhole.json:\n")
		for _, e := range out.Errors {
			fmt.Fprintf(&b, "- %s\n", e)
		}
		fmt.Fprintf(&b, "Next: %s\n", out.Next)
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: b.String()}}}
	}
	b.WriteString("keyhole apply would accept this keyhole.json.\n")
	if len(out.Problems) > 0 {
		b.WriteString("These servers cannot start as written:\n")
		for _, p := range out.Problems {
			fmt.Fprintf(&b, "- %s: %s\n", p.Server, p.Message)
		}
	}
	list := func(what string, names []string) {
		if len(names) > 0 {
			fmt.Fprintf(&b, "keyhole apply will %s: %s\n", what, strings.Join(names, ", "))
		}
	}
	list("add", out.Added)
	list("change", out.Changed)
	list("remove", out.Removed)
	list("ask the user to approve, in a dialog,", out.Approvals)
	if len(out.Added)+len(out.Changed)+len(out.Removed) == 0 {
		b.WriteString("Nothing changes compared with the spec last applied.\n")
	}
	fmt.Fprintf(&b, "Next: %s\n", out.Next)
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: b.String()}}}
}
