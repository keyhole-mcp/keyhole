package codex_test

import (
	"errors"
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/pelletier/go-toml/v2"

	"github.com/keyhole-mcp/keyhole/internal/harness"
	_ "github.com/keyhole-mcp/keyhole/internal/harness/codex"
)

var update = flag.Bool("update", false, "rewrite golden files")

func entry(name string) harness.Entry {
	return harness.Entry{Name: name, URL: "http://127.0.0.1:7317/p/proj-1234abcd/" + name + "/mcp",
		Headers: map[string]string{"Authorization": "Bearer TOKEN"}}
}

func emitter(t *testing.T) harness.Emitter {
	t.Helper()
	e, err := harness.Get("codex")
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func write(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), ".codex", "config.toml")
	if content != "" {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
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
	if err := toml.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

const existing = `model = "o3"

[mcp_servers.mine]
command = "x"

[profiles.fast]
model = "mini"
`

func TestDefaultPathAndWarning(t *testing.T) {
	e := emitter(t)
	if got := e.DefaultPath("/x"); got != "/x/.codex/config.toml" {
		t.Fatal(got)
	}
	w, ok := e.(harness.Warner)
	if !ok {
		t.Fatal("codex must implement Warner")
	}
	if !reflect.DeepEqual(w.Warnings(), []string{"Codex only reads .codex/config.toml in trusted projects."}) {
		t.Fatalf("warnings %v", w.Warnings())
	}
}

func TestCodexTomlRoundTrip(t *testing.T) {
	p := write(t, existing)
	managed, err := emitter(t).Write(p, []harness.Entry{entry("gh")}, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(managed, []string{"gh"}) {
		t.Fatal(managed)
	}
	m := decode(t, p)
	if m["model"] != "o3" {
		t.Fatal("model lost")
	}
	if m["profiles"].(map[string]any)["fast"].(map[string]any)["model"] != "mini" {
		t.Fatal("profiles lost")
	}
	s := m["mcp_servers"].(map[string]any)
	if s["mine"].(map[string]any)["command"] != "x" {
		t.Fatal("mine lost")
	}
	gh := s["gh"].(map[string]any)
	if gh["startup_timeout_sec"] != int64(90) || gh["url"] != entry("gh").URL {
		t.Fatalf("gh %v", gh)
	}
	if gh["http_headers"].(map[string]any)["Authorization"] != "Bearer TOKEN" {
		t.Fatal("headers")
	}
	fi, _ := os.Stat(p)
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode())
	}
}

func TestCreatesDir(t *testing.T) {
	p := write(t, "")
	if _, err := emitter(t).Write(p, []harness.Entry{entry("gh")}, nil, false); err != nil {
		t.Fatal(err)
	}
	fi, _ := os.Stat(filepath.Dir(p))
	if fi.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode %v", fi.Mode())
	}
}

func TestEmitRefusesForeignEntry(t *testing.T) {
	p := write(t, existing)
	_, err := emitter(t).Write(p, []harness.Entry{entry("mine")}, nil, false)
	if !errors.Is(err, harness.ErrForeignEntry) {
		t.Fatalf("got %v", err)
	}
	if b, _ := os.ReadFile(p); string(b) != existing {
		t.Fatal("file modified")
	}
	if _, err := emitter(t).Write(p, []harness.Entry{entry("mine")}, nil, true); err != nil {
		t.Fatal(err)
	}
	mine := decode(t, p)["mcp_servers"].(map[string]any)["mine"].(map[string]any)
	if mine["url"] == nil {
		t.Fatal("not overwritten")
	}
}

func TestRemovesStaleManaged(t *testing.T) {
	p := write(t, existing)
	e := emitter(t)
	if _, err := e.Write(p, []harness.Entry{entry("old"), entry("new")}, nil, false); err != nil {
		t.Fatal(err)
	}
	managed, err := e.Write(p, []harness.Entry{entry("new")}, []string{"old", "new"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(managed, []string{"new"}) {
		t.Fatal(managed)
	}
	s := decode(t, p)["mcp_servers"].(map[string]any)
	if _, ok := s["old"]; ok {
		t.Fatal("old remains")
	}
	if _, ok := s["mine"]; !ok {
		t.Fatal("mine lost")
	}
}

func TestUnparseableNotOverwritten(t *testing.T) {
	p := write(t, "this is = = not toml")
	if _, err := emitter(t).Write(p, []harness.Entry{entry("gh")}, nil, true); err == nil {
		t.Fatal("want error")
	}
	if b, _ := os.ReadFile(p); string(b) != "this is = = not toml" {
		t.Fatal("overwritten")
	}
}

func TestInvalidName(t *testing.T) {
	p := write(t, "")
	bad := entry("x")
	bad.Name = "a.b"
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
	keep := p + ".keep"
	if err := os.Link(p, keep); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Write(p, []harness.Entry{entry("gh")}, []string{"gh"}, false); err != nil {
		t.Fatal(err)
	}
	a, _ := os.Stat(p)
	b, _ := os.Stat(keep)
	if !os.SameFile(a, b) {
		t.Fatal("file was rewritten")
	}
}

func TestGolden(t *testing.T) {
	p := write(t, existing)
	if _, err := emitter(t).Write(p, []harness.Entry{entry("gh"), entry("db")}, nil, false); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(p)
	golden := filepath.Join("testdata", "merged.golden.toml")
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

func TestDetect(t *testing.T) {
	for _, c := range []struct {
		name string
		path string // created in the project; a trailing slash makes a directory
		want bool
	}{
		{"empty project", "", false},
		{"directory", ".codex/", true},
		{"file named like the directory", ".codex", false},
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
