package builtin

import (
	"slices"
	"strings"
	"testing"

	"github.com/keyhole-mcp/keyhole/internal/spec"
)

func validate(t *testing.T, st State, doc string) (ValidateOutput, string) {
	t.Helper()
	res := call(t, st, "validate", map[string]any{"spec": doc})
	if res.IsError {
		t.Fatalf("tool error: %s", text(res))
	}
	return structured[ValidateOutput](t, res), text(res)
}

func TestValidateParseError(t *testing.T) {
	out, _ := validate(t, newFake(), `{"mcpServers":`)
	if out.OK || len(out.Errors) != 1 || !strings.Contains(out.Errors[0], "parse keyhole.json") {
		t.Fatalf("out = %+v", out)
	}
}

func TestValidateUnknownField(t *testing.T) {
	out, _ := validate(t, newFake(), `{"mcpServers":{"a":{"command":"x","bogus":1}}}`)
	if out.OK || len(out.Errors) == 0 {
		t.Fatalf("out = %+v", out)
	}
}

func TestValidateReservedName(t *testing.T) {
	out, _ := validate(t, newFake(), `{"mcpServers":{"keyhole":{"command":"x"}}}`)
	if out.OK || len(out.Errors) != 1 || !strings.Contains(out.Errors[0], "reserved") {
		t.Fatalf("out = %+v", out)
	}
}

func TestValidateEmptyForms(t *testing.T) {
	for _, doc := range []string{`null`, `{}`, `{"mcpServers":null}`} {
		out, _ := validate(t, newFake(), doc)
		if !out.OK || len(out.Errors) != 0 || len(out.Problems) != 0 {
			t.Errorf("%s: out = %+v", doc, out)
		}
	}
}

func TestValidateTooLarge(t *testing.T) {
	doc := `{"mcpServers":{}}` + strings.Repeat(" ", MaxValidateInput+1-len(`{"mcpServers":{}}`))
	res := call(t, newFake(), "validate", map[string]any{"spec": doc})
	if !res.IsError || !strings.Contains(text(res), "1 MiB") {
		t.Fatalf("IsError=%v text=%q", res.IsError, text(res))
	}
}

func TestValidateMissingProvider(t *testing.T) {
	st := newFake()
	out, _ := validate(t, st, `{"mcpServers":{"gh":{"command":"gh-mcp","env":{"T":"${op://V/I/f}"}}}}`)
	s := spec.Server{Command: "gh-mcp", Env: map[string]string{"T": "${op://V/I/f}"}}
	want := MissingProvider("gh", s, st.schemes)
	if !out.OK || len(out.Problems) != 1 || out.Problems[0].Server != "gh" || out.Problems[0].Message != want {
		t.Fatalf("out = %+v, want one problem %q", out, want)
	}
	if !strings.Contains(want, "enable [providers.onepassword]") {
		t.Fatalf("message %q does not say how to enable the provider", want)
	}
}

func TestValidateCommandNotFound(t *testing.T) {
	st := newFake()
	st.missing = map[string]bool{"nope": true, "/opt/x/bin/gone": true}
	out, _ := validate(t, st, `{"mcpServers":{
		"a":{"command":"nope"},
		"b":{"command":"/opt/x/bin/gone"},
		"c":{"command":"./rel/cmd"}}}`)
	if !out.OK || len(out.Problems) != 2 {
		t.Fatalf("out = %+v, want two problems", out)
	}
	for i, name := range []string{"a", "b"} {
		p := out.Problems[i]
		if p.Server != name || !strings.Contains(p.Message, "daemon's PATH") && !strings.Contains(p.Message, "not found") {
			t.Errorf("problem %d = %+v", i, p)
		}
	}
	for _, w := range []string{"daemon's PATH", "keyhole service install", "restart keyhole daemon"} {
		if !strings.Contains(out.Problems[0].Message, w) {
			t.Errorf("bare-name problem %q does not mention %q", out.Problems[0].Message, w)
		}
	}
	if slices.Contains(st.looked, "./rel/cmd") {
		t.Errorf("relative command was looked up: %v", st.looked)
	}
}

func TestValidateDiffAgainstStored(t *testing.T) {
	st := newFake()
	st.stored = &spec.File{MCPServers: map[string]spec.Server{
		"a": {Command: "x"},
		"b": {URL: "https://b.example/mcp"},
	}}
	out, txt := validate(t, st, `{"mcpServers":{
		"a":{"command":"x","env":{"K":"v"}},
		"c":{"url":"https://c.example/mcp"}}}`)
	if !out.OK || !slices.Equal(out.Added, []string{"c"}) || !slices.Equal(out.Changed, []string{"a"}) ||
		!slices.Equal(out.Removed, []string{"b"}) || !slices.Equal(out.Approvals, []string{"a"}) {
		t.Fatalf("out = %+v", out)
	}
	if !strings.Contains(txt, "keyhole apply") {
		t.Errorf("text does not mention keyhole apply: %q", txt)
	}
}

func TestValidateNoStoredSpec(t *testing.T) {
	out, _ := validate(t, newFake(), `{"mcpServers":{"a":{"command":"x"},"b":{"url":"https://b.example/mcp"}}}`)
	if !slices.Equal(out.Added, []string{"a", "b"}) || len(out.Changed)+len(out.Removed) != 0 {
		t.Fatalf("out = %+v", out)
	}
}

// apply reports a server with a missing provider or command as an error and
// shows no dialog for it, so validate must not promise one.
func TestValidateNoApprovalForServersWithProblems(t *testing.T) {
	st := newFake()
	st.missing = map[string]bool{"nope": true}
	out, _ := validate(t, st, `{"mcpServers":{
		"a":{"command":"nope"},
		"b":{"command":"x","env":{"T":"${op://V/I/f}"}},
		"c":{"command":"x"}}}`)
	if !slices.Equal(out.Approvals, []string{"c"}) {
		t.Fatalf("approvals = %v, want [c]", out.Approvals)
	}
}

// Clients that show only structuredContent must still get the next step.
func TestValidateStructuredHasNext(t *testing.T) {
	for doc, want := range map[string]string{
		`{"mcpServers":{"a":{"url":"https://example.com/mcp"}}}`: "keyhole apply",
		`{"mcpServers":`: "validate",
	} {
		res := call(t, newFake(), "validate", map[string]any{"spec": doc})
		next, _ := structured[map[string]any](t, res)["next"].(string)
		if !strings.Contains(next, want) || !strings.Contains(text(res), next) {
			t.Errorf("%s: next = %q, text %q", doc, next, text(res))
		}
	}
}
