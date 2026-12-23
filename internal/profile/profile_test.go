package profile

import (
	"bytes"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/keyhole-mcp/keyhole/internal/spec"
)

func TestProfileIDSymlinkAndSpaces(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "My Proj ü")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	id, err := ID(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(id, "my-proj-") {
		t.Fatalf("id %q", id)
	}
	if !regexp.MustCompile(`-[0-9a-f]{8}$`).MatchString(id) {
		t.Fatalf("id %q lacks hash suffix", id)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	id2, err := ID(link)
	if err != nil || id2 != id {
		t.Fatalf("symlink id %q err %v want %q", id2, err, id)
	}
	other := filepath.Join(root, "x", "My Proj ü")
	if err := os.MkdirAll(other, 0o700); err != nil {
		t.Fatal(err)
	}
	id3, _ := ID(other)
	if id3 == id {
		t.Fatal("different dirs same id")
	}
	if _, err := ID(filepath.Join(root, "missing")); err == nil {
		t.Fatal("want error for missing dir")
	}
}

func TestProfileIDLongBasename(t *testing.T) {
	dir := filepath.Join(t.TempDir(), strings.Repeat("A", 80))
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	id, err := ID(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(id) != 32+1+8 || !strings.HasPrefix(id, strings.Repeat("a", 32)+"-") {
		t.Fatalf("id %q", id)
	}
}

const ref = "${op://Vault/Item/field}"

func sample() Profile {
	return Profile{
		ID: "p-12345678", ProjectDir: "/x", Token: "tok",
		Spec: spec.File{MCPServers: map[string]spec.Server{
			"a": {Command: "cmd", Args: []string{"1"}, Env: map[string]string{"K": ref}},
		}},
		Harnesses: map[string][]string{"claude-code": {"a"}},
		Updated:   time.Unix(100, 0).UTC(),
	}
}

func TestStoreRoundTripAndPerms(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state", "profiles.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Put(sample()); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(path)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v err %v", fi.Mode(), err)
	}
	di, _ := os.Stat(filepath.Dir(path))
	if di.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode %v", di.Mode())
	}
	raw, _ := os.ReadFile(path)
	if !strings.Contains(string(raw), ref) || strings.Contains(string(raw), "s3cret-value") {
		t.Fatalf("file content unexpected")
	}
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := s2.Get("p-12345678")
	if !ok || !reflect.DeepEqual(got, sample()) {
		t.Fatalf("got %+v", got)
	}
	if err := s2.Delete("p-12345678"); err != nil {
		t.Fatal(err)
	}
	s3, _ := Open(path)
	if len(s3.List()) != 0 {
		t.Fatal("not deleted")
	}
}

// Stores written before a project could have several harnesses hold one
// "harness" and its "managed" names.
func TestOpenReadsSingleHarnessProfiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "profiles.json")
	old := `[{"id":"a-1","projectDir":"/a","token":"t","harness":"codex","spec":{"mcpServers":{}},"managed":["gh","keyhole"]},
		{"id":"b-1","projectDir":"/b","token":"t","harness":"claude-code","spec":{"mcpServers":{}},"managed":null}]`
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := s.Get("a-1")
	if want := map[string][]string{"codex": {"gh", "keyhole"}}; !reflect.DeepEqual(a.Harnesses, want) {
		t.Fatalf("a: %v", a.Harnesses)
	}
	if a.Token != "t" || a.ProjectDir != "/a" {
		t.Fatalf("a: other fields lost")
	}
	// Nothing was written for b, so it has no harness yet.
	if b, _ := s.Get("b-1"); len(b.Harnesses) != 0 {
		t.Fatalf("b: %v", b.Harnesses)
	}
	if err := s.Put(a); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	if strings.Contains(string(raw), `"managed"`) || strings.Contains(string(raw), `"harness"`) {
		t.Fatalf("old fields written back: %s", raw)
	}
}

func TestOpenCorruptFails(t *testing.T) {
	path := filepath.Join(t.TempDir(), "profiles.json")
	if err := os.WriteFile(path, []byte("{nope"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(path); err == nil {
		t.Fatal("want error")
	}
	if b, _ := os.ReadFile(path); string(b) != "{nope" {
		t.Fatal("corrupt file modified")
	}
}

func TestGetListReturnCopies(t *testing.T) {
	s, _ := Open(filepath.Join(t.TempDir(), "p.json"))
	if err := s.Put(sample()); err != nil {
		t.Fatal(err)
	}
	g, _ := s.Get("p-12345678")
	g.Harnesses["claude-code"][0] = "zzz"
	g.Harnesses["new"] = nil
	g.Spec.MCPServers["a"] = spec.Server{Command: "evil"}
	g.Spec.MCPServers["new"] = spec.Server{}
	l := s.List()
	l[0].Harnesses["claude-code"][0] = "yyy"
	l[0].Spec.MCPServers["a"].Env["K"] = "mut"
	g2, _ := s.Get("p-12345678")
	if !reflect.DeepEqual(g2, sample()) {
		t.Fatalf("internal state mutated: %+v", g2)
	}
	// Put must copy too.
	p := sample()
	if err := s.Put(p); err != nil {
		t.Fatal(err)
	}
	p.Harnesses["claude-code"][0] = "q"
	p.Spec.MCPServers["a"].Env["K"] = "q"
	g3, _ := s.Get("p-12345678")
	if !reflect.DeepEqual(g3, sample()) {
		t.Fatal("put aliasing")
	}
}

func TestTouchThrottleAndFlush(t *testing.T) {
	path := filepath.Join(t.TempDir(), "p.json")
	s, _ := Open(path)
	if err := s.Put(sample()); err != nil {
		t.Fatal(err)
	}
	base := time.Unix(1000, 0).UTC()
	now := base
	s.now = func() time.Time { return now }
	s.Touch("nope", base) // no-op
	s.Touch("p-12345678", base)
	read := func() Profile {
		s2, _ := Open(path)
		p, _ := s2.Get("p-12345678")
		return p
	}
	// The fake clock is behind the real-time save done by Put, so this touch is
	// not persisted by the throttle; Flush persists it.
	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}
	if !read().LastUsed.Equal(base) {
		t.Fatalf("flush did not persist: %v", read().LastUsed)
	}
	now = base.Add(10 * time.Second)
	t1 := base.Add(10 * time.Second)
	s.Touch("p-12345678", t1)
	if g, _ := s.Get("p-12345678"); !g.LastUsed.Equal(t1) {
		t.Fatal("memory not updated")
	}
	if !read().LastUsed.Equal(base) {
		t.Fatal("persisted too soon")
	}
	now = base.Add(2 * time.Minute)
	t2 := now
	s.Touch("p-12345678", t2)
	if !read().LastUsed.Equal(t2) {
		t.Fatal("not persisted after a minute")
	}
	now = now.Add(time.Second)
	t3 := now
	s.Touch("p-12345678", t3)
	if read().LastUsed.Equal(t3) {
		t.Fatal("persisted too soon")
	}
	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}
	if !read().LastUsed.Equal(t3) {
		t.Fatal("flush did not persist pending")
	}
}

func TestDiff(t *testing.T) {
	mk := func(m map[string]string) spec.File {
		f := spec.File{MCPServers: map[string]spec.Server{}}
		for k, v := range m {
			f.MCPServers[k] = spec.Server{Command: v}
		}
		return f
	}
	a, r, c := Diff(mk(map[string]string{"keep": "x", "gone": "x", "chg": "x"}), mk(map[string]string{"keep": "x", "new": "x", "chg": "y"}))
	if !reflect.DeepEqual(a, []string{"new"}) || !reflect.DeepEqual(r, []string{"gone"}) || !reflect.DeepEqual(c, []string{"chg"}) {
		t.Fatalf("%v %v %v", a, r, c)
	}
}

func TestPrunable(t *testing.T) {
	now := time.Now()
	dir := t.TempDir()
	age := 30 * 24 * time.Hour
	if !Prunable(Profile{ProjectDir: filepath.Join(dir, "missing"), LastUsed: now}, now, age) {
		t.Fatal("missing dir")
	}
	if Prunable(Profile{ProjectDir: dir, LastUsed: now.Add(-time.Hour)}, now, age) {
		t.Fatal("recent")
	}
	if !Prunable(Profile{ProjectDir: dir, LastUsed: now.Add(-31 * 24 * time.Hour)}, now, age) {
		t.Fatal("old")
	}
}

func TestTokenUnique(t *testing.T) {
	a, b := NewToken(), NewToken()
	if a == b || len(a) != 43 || strings.ContainsAny(a, "+/=") {
		t.Fatalf("%q %q", a, b)
	}
}

func TestPutDeleteFailureLeavesStateUnchanged(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	dir := filepath.Join(t.TempDir(), "state")
	s, err := Open(filepath.Join(dir, "profiles.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Put(sample()); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(dir, 0o700) }()
	changed := sample()
	changed.Token = "other"
	if err := s.Put(changed); err == nil {
		t.Fatal("want put error")
	}
	second := sample()
	second.ID = "second-00000000"
	if err := s.Put(second); err == nil {
		t.Fatal("want put error")
	}
	if err := s.Delete("p-12345678"); err == nil {
		t.Fatal("want delete error")
	}
	if g, ok := s.Get("p-12345678"); !ok || !reflect.DeepEqual(g, sample()) {
		t.Fatalf("state changed: %+v", g)
	}
	if l := s.List(); len(l) != 1 {
		t.Fatalf("list %d", len(l))
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	ents, _ := os.ReadDir(dir)
	if len(ents) != 1 {
		t.Fatalf("leftover files: %v", ents)
	}
}

func TestOpenTightensExistingDirPerms(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(filepath.Join(dir, "profiles.json")); err != nil {
		t.Fatal(err)
	}
	fi, _ := os.Stat(dir)
	if fi.Mode().Perm() != 0o700 {
		t.Fatalf("mode %v", fi.Mode().Perm())
	}
}

func TestPrunableZeroLastUsed(t *testing.T) {
	now := time.Now()
	dir := t.TempDir()
	age := 30 * 24 * time.Hour
	if Prunable(Profile{ProjectDir: dir, Updated: now.Add(-time.Hour)}, now, age) {
		t.Fatal("fresh profile with zero LastUsed must not be prunable")
	}
	if !Prunable(Profile{ProjectDir: dir, Updated: now.Add(-60 * 24 * time.Hour)}, now, age) {
		t.Fatal("old Updated with zero LastUsed should be prunable")
	}
	if Prunable(Profile{ProjectDir: dir}, now, age) {
		t.Fatal("both zero: only missing dir prunes")
	}
	if !Prunable(Profile{ProjectDir: filepath.Join(dir, "gone")}, now, age) {
		t.Fatal("missing dir")
	}
}

func TestProfileIDInvalidBasename(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "ü ü")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	id, err := ID(dir)
	if err != nil || !regexp.MustCompile(`^----[0-9a-f]{8}$`).MatchString(id) {
		t.Fatalf("id %q err %v", id, err)
	}
	root, err := ID("/")
	if err != nil || !regexp.MustCompile(`^--[0-9a-f]{8}$`).MatchString(root) {
		t.Fatalf("root id %q err %v", root, err)
	}
}

func TestDiffNilServers(t *testing.T) {
	a, r, c := Diff(spec.File{}, spec.File{MCPServers: map[string]spec.Server{"x": {Command: "c"}}})
	if !reflect.DeepEqual(a, []string{"x"}) || r != nil || c != nil {
		t.Fatalf("%v %v %v", a, r, c)
	}
	a, r, c = Diff(spec.File{MCPServers: map[string]spec.Server{"x": {}}}, spec.File{})
	if a != nil || !reflect.DeepEqual(r, []string{"x"}) || c != nil {
		t.Fatalf("%v %v %v", a, r, c)
	}
}

func TestPrunableKeepsDirOnStatErrorOtherThanNotExist(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	parent := filepath.Join(t.TempDir(), "locked")
	dir := filepath.Join(parent, "project")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(parent, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(parent, 0o700) })
	if _, err := os.Stat(dir); err == nil || errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("setup: want a permission error, got %v", err)
	}
	now := time.Now()
	if Prunable(Profile{ID: "p-1", ProjectDir: dir, LastUsed: now}, now, time.Hour) {
		t.Fatal("unreadable dir must not be pruned")
	}
	if !strings.Contains(logs.String(), "level=WARN") || !strings.Contains(logs.String(), "p-1") {
		t.Fatalf("want a warning naming the profile, got %q", logs.String())
	}
}
