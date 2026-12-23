package spec

import (
	"strings"
	"testing"
)

func TestParseRejectsUnknownField(t *testing.T) {
	_, err := Parse([]byte(`{"mcpServers":{"a":{"command":"x","bogus":1}}}`))
	if err == nil {
		t.Fatal("want error")
	}
}

func mustParse(t *testing.T, s string) File {
	t.Helper()
	f, err := Parse([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestValidateServerName(t *testing.T) {
	for _, n := range []string{"my server", "a.b", ""} {
		f := File{MCPServers: map[string]Server{n: {Command: "x"}}}
		if err := f.Validate(); err == nil {
			t.Errorf("%q: want error", n)
		}
	}
	f := File{MCPServers: map[string]Server{"git-hub_2": {Command: "x"}}}
	if err := f.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestValidateBareVarRejected(t *testing.T) {
	f := mustParse(t, `{"mcpServers":{"a":{"command":"x","env":{"K":"${TOKEN}"}}}}`)
	err := f.Validate()
	if err == nil || !strings.Contains(err.Error(), "a") {
		t.Fatalf("err = %v", err)
	}
}

func TestValidateTypeInference(t *testing.T) {
	bad := map[string]Server{
		"both":     {Command: "x", URL: "http://h"},
		"neither":  {},
		"stdiourl": {Type: "stdio", URL: "http://h"},
		"httpcmd":  {Type: "http", Command: "x"},
		"weird":    {Type: "sse", Command: "x"},
		"badenv":   {Command: "x", EnvFrom: []string{"nocolon"}},
		"badsch":   {Command: "x", EnvFrom: []string{"zzz:ref"}},
		"emptyref": {Command: "x", EnvFrom: []string{"op-env:"}},
		"badurl":   {URL: "http://h/${X}"},
		"badhdr":   {URL: "http://h", Headers: map[string]string{"A": "${X}"}},
	}
	for n, s := range bad {
		f := File{MCPServers: map[string]Server{n: s}}
		err := f.Validate()
		if err == nil || !strings.Contains(err.Error(), n) {
			t.Errorf("%s: err = %v", n, err)
		}
	}
	good := File{MCPServers: map[string]Server{
		"s": {Command: "x", EnvFrom: []string{"op-env:abc"}},
		"h": {URL: "http://h", Type: "http", Headers: map[string]string{"A": "${keyring:t}"}},
	}}
	if err := good.Validate(); err != nil {
		t.Fatal(err)
	}
}

// Only op-env provides sets; another known scheme in envFrom would pass
// apply and fail only when the server starts.
func TestValidateEnvFromNeedsSetScheme(t *testing.T) {
	for _, e := range []string{"keyring:acct", "op:op://V/I/f"} {
		f := File{MCPServers: map[string]Server{"s": {Command: "x", EnvFrom: []string{e}}}}
		err := f.Validate()
		if err == nil || !strings.Contains(err.Error(), "op-env") {
			t.Errorf("envFrom %q: err = %v; want an error naming op-env", e, err)
		}
		if _, perr := ParseEnvFrom(e); perr == nil {
			t.Errorf("ParseEnvFrom(%q) succeeded", e)
		}
	}
}

func TestRefs(t *testing.T) {
	s := Server{Command: "c", Args: []string{"${keyring:a}"}, Env: map[string]string{"K": "${op://V/I/f}"},
		EnvFrom: []string{"op-env:E"}, Cwd: "${keyring:a}"}
	refs := s.Refs()
	if len(refs) != 3 {
		t.Fatalf("refs = %v", refs)
	}
	found := false
	for _, r := range refs {
		if r.Scheme == "op-env" && r.Path == "E" {
			found = true
		}
	}
	if !found {
		t.Fatalf("envFrom ref missing: %v", refs)
	}
}

func TestHashIgnoresMapOrder(t *testing.T) {
	a := mustParse(t, `{"mcpServers":{"a":{"command":"x","env":{"A":"1","B":"2"}}}}`).MCPServers["a"]
	b := mustParse(t, `{"mcpServers":{"a":{"env":{"B":"2","A":"1"},"command":"x"}}}`).MCPServers["a"]
	if a.Hash() != b.Hash() {
		t.Fatal("hash differs")
	}
	c := a
	c.Shared = true
	if c.Hash() == a.Hash() {
		t.Fatal("shared must change hash")
	}
	d := a
	d.Type = "stdio"
	if d.Hash() != a.Hash() {
		t.Fatal("inferred type must normalize")
	}
}

func TestValidateRefsInCommandAndCwd(t *testing.T) {
	for field, sv := range map[string]Server{
		"command": {Command: "${keyring:x}"},
		"cwd":     {Command: "c", Cwd: "${keyring:x}"},
	} {
		err := File{MCPServers: map[string]Server{"gh": sv}}.Validate()
		if err == nil || !strings.Contains(err.Error(), `server "gh"`) || !strings.Contains(err.Error(), "not allowed in "+field) {
			t.Errorf("%s: err = %v", field, err)
		}
	}
	ok := File{MCPServers: map[string]Server{"gh": {Command: "c$${x}", Cwd: "$${y}"}}}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestValidateEnvKeys(t *testing.T) {
	for _, k := range []string{"", "A=B", "A\x00B"} {
		f := File{MCPServers: map[string]Server{"gh": {Command: "c", Env: map[string]string{k: "v"}}}}
		err := f.Validate()
		if err == nil || !strings.Contains(err.Error(), `server "gh"`) {
			t.Errorf("key %q: err = %v", k, err)
		}
	}
}

func TestValidateRejectsReservedName(t *testing.T) {
	err := File{MCPServers: map[string]Server{"keyhole": {Command: "x"}}}.Validate()
	if err == nil || !strings.Contains(err.Error(), "reserved") {
		t.Fatalf("err = %v, want a reserved-name error", err)
	}
	for _, n := range []string{"Keyhole", "keyhole2"} {
		if err := (File{MCPServers: map[string]Server{n: {Command: "x"}}}).Validate(); err != nil {
			t.Errorf("%s: %v", n, err)
		}
	}
}

// NeedsApproval is the one rule behind spec.Server.NeedsApproval and
// approval.Request.NeedsApproval.
func TestNeedsApprovalRule(t *testing.T) {
	for _, c := range []struct {
		stdio bool
		refs  int
		want  bool
	}{{false, 0, false}, {true, 0, true}, {false, 1, true}, {true, 2, true}} {
		if got := NeedsApproval(c.stdio, c.refs); got != c.want {
			t.Errorf("NeedsApproval(%v, %d) = %v", c.stdio, c.refs, got)
		}
	}
}

func TestServerNeedsApproval(t *testing.T) {
	for _, tc := range []struct {
		s    Server
		want bool
	}{
		{Server{Command: "x"}, true},
		{Server{URL: "https://a"}, false},
		{Server{URL: "https://a", Headers: map[string]string{"A": "${keyring:t}"}}, true},
	} {
		if got := tc.s.NeedsApproval(); got != tc.want {
			t.Errorf("%+v: got %v, want %v", tc.s, got, tc.want)
		}
	}
}
