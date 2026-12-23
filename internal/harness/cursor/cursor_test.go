package cursor_test

import (
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/keyhole-mcp/keyhole/internal/harness"
	_ "github.com/keyhole-mcp/keyhole/internal/harness/cursor"
)

var update = flag.Bool("update", false, "rewrite golden files")

func entry(name string) harness.Entry {
	return harness.Entry{Name: name, URL: "http://127.0.0.1:7317/p/proj-1234abcd/" + name + "/mcp",
		Headers: map[string]string{"Authorization": "Bearer TOKEN"}}
}

func emitter(t *testing.T) harness.Emitter {
	t.Helper()
	e, err := harness.Get("cursor")
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func write(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "mcp.json")
	if content != "" {
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return p
}

func decode(t *testing.T, p string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestDefaultPath(t *testing.T) {
	if got := emitter(t).DefaultPath("/x"); got != "/x/.cursor/mcp.json" {
		t.Fatal(got)
	}
	if emitter(t).Name() != "cursor" {
		t.Fatal("name")
	}
}

func TestCursorMergePreservesKeys(t *testing.T) {
	p := write(t, `{"mcpServers":{"mine":{"command":"x"}},"other":1}`)
	managed, err := emitter(t).Write(p, []harness.Entry{entry("gh")}, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(managed, []string{"gh"}) {
		t.Fatalf("managed %v", managed)
	}
	m := decode(t, p)
	if m["other"] != float64(1) {
		t.Fatal("other lost")
	}
	s := m["mcpServers"].(map[string]any)
	if s["mine"].(map[string]any)["command"] != "x" {
		t.Fatal("mine lost")
	}
	gh := s["gh"].(map[string]any)
	if gh["url"] != entry("gh").URL {
		t.Fatalf("gh %v", gh)
	}
	// Cursor tells remote servers by url; its documented entry has no type.
	if _, ok := gh["type"]; ok {
		t.Fatalf("unexpected type: %v", gh)
	}
	if gh["headers"].(map[string]any)["Authorization"] != "Bearer TOKEN" {
		t.Fatal("headers")
	}
	fi, _ := os.Stat(p)
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode())
	}
}

func TestEmitRefusesForeignEntry(t *testing.T) {
	orig := `{"mcpServers":{"gh":{"command":"mine"}}}`
	p := write(t, orig)
	_, err := emitter(t).Write(p, []harness.Entry{entry("gh")}, nil, false)
	if !errors.Is(err, harness.ErrForeignEntry) {
		t.Fatalf("got %v", err)
	}
	if b, _ := os.ReadFile(p); string(b) != orig {
		t.Fatal("file modified")
	}
	if _, err := emitter(t).Write(p, []harness.Entry{entry("gh")}, nil, true); err != nil {
		t.Fatal(err)
	}
	if decode(t, p)["mcpServers"].(map[string]any)["gh"].(map[string]any)["url"] != entry("gh").URL {
		t.Fatal("not overwritten")
	}
}

func TestOverwritesPreviouslyManaged(t *testing.T) {
	p := write(t, "")
	e := emitter(t)
	if _, err := e.Write(p, []harness.Entry{entry("gh")}, nil, false); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Write(p, []harness.Entry{entry("gh")}, []string{"gh"}, false); err != nil {
		t.Fatal(err)
	}
}

func TestRemovesStaleManaged(t *testing.T) {
	p := write(t, `{"mcpServers":{"mine":{},"old":{"url":"http://127.0.0.1:1/"}}}`)
	managed, err := emitter(t).Write(p, []harness.Entry{entry("b"), entry("a")}, []string{"old"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(managed, []string{"a", "b"}) {
		t.Fatalf("managed %v", managed)
	}
	s := decode(t, p)["mcpServers"].(map[string]any)
	if _, ok := s["old"]; ok {
		t.Fatal("old not removed")
	}
	if _, ok := s["mine"]; !ok {
		t.Fatal("mine removed")
	}
}

func TestUnparseableNotOverwritten(t *testing.T) {
	p := write(t, `{not json`)
	if _, err := emitter(t).Write(p, []harness.Entry{entry("gh")}, nil, true); err == nil {
		t.Fatal("want error")
	}
	if b, _ := os.ReadFile(p); string(b) != `{not json` {
		t.Fatal("overwritten")
	}
	p = write(t, `{"mcpServers":[]}`)
	if _, err := emitter(t).Write(p, []harness.Entry{entry("gh")}, nil, true); err == nil {
		t.Fatal("want error for non-object mcpServers")
	}
}

func TestInvalidName(t *testing.T) {
	p := write(t, "")
	bad := entry("x")
	bad.Name = `a"b`
	if _, err := emitter(t).Write(p, []harness.Entry{bad}, nil, false); err == nil {
		t.Fatal("want error")
	}
}

func TestNoRewriteWhenIdentical(t *testing.T) {
	p := write(t, "")
	e := emitter(t)
	if _, err := e.Write(p, []harness.Entry{entry("gh")}, nil, false); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(filepath.Dir(p), "keep")
	if err := os.Link(p, old); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Write(p, []harness.Entry{entry("gh")}, []string{"gh"}, false); err != nil {
		t.Fatal(err)
	}
	a, _ := os.Stat(p)
	b, _ := os.Stat(old)
	if !os.SameFile(a, b) {
		t.Fatal("file was rewritten")
	}
}

func TestGolden(t *testing.T) {
	p := write(t, `{"other":1,"mcpServers":{"mine":{"command":"x","args":["a"]}}}`)
	_, err := emitter(t).Write(p, []harness.Entry{entry("gh"), entry("db")}, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(p)
	golden := filepath.Join("testdata", "merged.golden.json")
	if *update {
		if err := os.WriteFile(golden, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Fatalf("golden mismatch:\n%s", got)
	}
}

func TestTrailingContentRejected(t *testing.T) {
	orig := `{"mcpServers":{}} {"x":1}`
	p := write(t, orig)
	if _, err := emitter(t).Write(p, []harness.Entry{entry("gh")}, nil, true); err == nil {
		t.Fatal("want error")
	}
	if b, _ := os.ReadFile(p); string(b) != orig {
		t.Fatal("overwritten")
	}
}

func TestCreatesParentDirectory(t *testing.T) {
	dir := t.TempDir()
	e := emitter(t)
	p := e.DefaultPath(dir)
	if _, err := e.Write(p, []harness.Entry{entry("gh")}, nil, false); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode())
	}
}

func TestDetect(t *testing.T) {
	for _, c := range []struct {
		name string
		path string // created in the project; a trailing slash makes a directory
		want bool
	}{
		{"empty project", "", false},
		{"directory", ".cursor/", true},
		{"file named like the directory", ".cursor", false},
		{"other harness", ".claude/", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			switch p := filepath.Join(dir, c.path); {
			case c.path == "":
			case strings.HasSuffix(c.path, "/"):
				if err := os.Mkdir(p, 0o755); err != nil {
					t.Fatal(err)
				}
			default:
				if err := os.WriteFile(p, []byte("{}"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if got := emitter(t).Detect(dir); got != c.want {
				t.Fatalf("Detect = %v, want %v", got, c.want)
			}
		})
	}
}
