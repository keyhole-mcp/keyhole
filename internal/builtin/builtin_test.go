package builtin

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mahe-fi/keyhole/internal/spec"
)

// sentinelToken stands for the endpoint token: the fake holds it, but State
// offers no way to read it, so no output may ever contain it.
const sentinelToken = "tok-SENTINEL-4f1c"

type fakeState struct {
	schemes []string
	stored  *spec.File
	missing map[string]bool // commands LookPath does not find

	token string //nolint:unused // see sentinelToken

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

func (f *fakeState) LookPath(file string) (string, error) {
	f.mu.Lock()
	f.looked = append(f.looked, file)
	f.mu.Unlock()
	if f.missing[file] {
		return "", errors.New("executable file not found in $PATH")
	}
	return "/usr/bin/" + file, nil
}

func newFake() *fakeState { return &fakeState{schemes: []string{"keyring"}, token: sentinelToken} }

// call runs one tool of a built-in server through an in-memory MCP session.
func call(t *testing.T, st State, tool string, args any) *mcp.CallToolResult {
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
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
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
	if strings.Join(names, ",") != "bootstrap,validate" {
		t.Fatalf("tools = %v, want [bootstrap validate]", names)
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
