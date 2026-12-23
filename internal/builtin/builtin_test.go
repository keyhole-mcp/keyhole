package builtin

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/keyhole-mcp/keyhole/internal/spec"
)

type fakeState struct {
	schemes []string
	stored  *spec.File
	missing map[string]bool // commands LookPath does not find

	profile  *ProfileInfo
	facts    map[string]ServerFacts
	headless string

	mu     sync.Mutex
	looked []string
}

func (f *fakeState) Schemes() []string { return f.schemes }

func (f *fakeState) StoredSpec(string) (spec.File, bool) {
	if f.stored == nil {
		return spec.File{}, false
	}
	return *f.stored, true
}

func (f *fakeState) Profile(string) (ProfileInfo, bool) {
	if f.profile == nil {
		return ProfileInfo{}, false
	}
	return *f.profile, true
}

func (f *fakeState) Facts(_, server string, _ spec.Server) ServerFacts { return f.facts[server] }

func (f *fakeState) Headless() string { return f.headless }

func (f *fakeState) LookPath(file string) (string, error) {
	f.mu.Lock()
	f.looked = append(f.looked, file)
	f.mu.Unlock()
	if f.missing[file] {
		return "", errors.New("executable file not found in $PATH")
	}
	return "/usr/bin/" + file, nil
}

func newFake() *fakeState { return &fakeState{schemes: []string{"keyring"}} }

// session connects a client to a built-in server through in-memory transports.
func session(t *testing.T, st State) *mcp.ClientSession {
	t.Helper()
	ctx := context.Background()
	ct, stt := mcp.NewInMemoryTransports()
	ss, err := New("p1", st).Server().Connect(ctx, stt, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

// call runs one tool of a built-in server through an in-memory MCP session.
func call(t *testing.T, st State, tool string, args any) *mcp.CallToolResult {
	t.Helper()
	res, err := session(t, st).CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func text(res *mcp.CallToolResult) string {
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

func structured[T any](t *testing.T, res *mcp.CallToolResult) T {
	t.Helper()
	var out T
	b, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("structured content %s: %v", b, err)
	}
	return out
}

func TestToolsListed(t *testing.T) {
	ctx := context.Background()
	ct, stt := mcp.NewInMemoryTransports()
	ss, err := New("p1", newFake()).Server().Connect(ctx, stt, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ss.Close() }()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cs.Close() }()
	res, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tl := range res.Tools {
		names = append(names, tl.Name)
	}
	if strings.Join(names, ",") != "bootstrap,status,validate" {
		t.Fatalf("tools = %v, want [bootstrap status validate]", names)
	}
}

// Claude Code puts server instructions in the system prompt even while it
// defers the tools, so they are how an agent learns to use keyhole.
func TestInstructionsSteerToBootstrap(t *testing.T) {
	ins := session(t, newFake()).InitializeResult().Instructions
	for _, w := range []string{"managed by keyhole", "bootstrap", "keyhole.json", ".mcp.json", ".codex/config.toml", ".cursor/mcp.json", "claude mcp add", "codex mcp add", "keyhole apply", "bypass keyhole's approval", "fails or is missing, call status"} {
		if !strings.Contains(ins, w) {
			t.Errorf("instructions lack %q: %q", w, ins)
		}
	}
	// apply merges only its own entries, so it overwrites nothing else.
	if strings.Contains(ins, "overwrite") {
		t.Errorf("instructions claim apply overwrites the harness file: %q", ins)
	}
}

func TestBootstrapDescriptionSaysWhen(t *testing.T) {
	res, err := session(t, newFake()).ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range res.Tools {
		if tl.Name == "bootstrap" && !strings.HasPrefix(tl.Description, "Call this before adding, changing or removing an MCP server") {
			t.Errorf("bootstrap description = %q", tl.Description)
		}
	}
}
