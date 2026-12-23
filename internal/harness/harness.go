// Package harness writes keyhole endpoint entries into the project config of
// an agent harness (Claude Code, Codex, Cursor). The files contain only localhost URLs
// and the endpoint token, never password-manager secrets.
package harness

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"sync"

	"github.com/keyhole-mcp/keyhole/internal/spec"
)

// Entry is one endpoint to emit.
type Entry struct {
	Name    string
	URL     string
	Headers map[string]string
}

// Emitter writes entries into one harness config file.
type Emitter interface {
	Name() string
	DefaultPath(projectDir string) string
	// Detect reports whether the project in projectDir is set up for this
	// harness. The rule is the emitter's own (a directory, a file, its
	// content); it must be cheap, change nothing and not use the network.
	Detect(projectDir string) bool
	// Write merges entries into the file at path. Entries named in
	// previouslyManaged are replaced; previously managed names absent from
	// entries are removed. It returns the sorted names now managed.
	Write(path string, entries []Entry, previouslyManaged []string, force bool) (managed []string, err error)
}

// Warner is implemented by emitters that have notes for the user. Emitters
// never print; the caller does.
type Warner interface {
	Warnings() []string
}

// ErrForeignEntry matches (errors.Is) the error returned when an entry name
// already exists in the file and is not managed by keyhole.
var ErrForeignEntry = errors.New("entry not managed by keyhole")

type foreignError struct{ name, path string }

func (e *foreignError) Error() string {
	if e.name == spec.ReservedName {
		return fmt.Sprintf("%q exists in %s and is not managed by keyhole; keyhole writes its built-in server under that name: remove that entry, or rerun with --force to replace it", e.name, e.path)
	}
	return fmt.Sprintf("%q exists in %s and is not managed by keyhole; use --force", e.name, e.path)
}

func (e *foreignError) Is(target error) bool { return target == ErrForeignEntry }

// ForeignEntry returns the ErrForeignEntry error for name in path.
func ForeignEntry(name, path string) error { return &foreignError{name, path} }

var nameRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// ValidName reports whether name is a valid server name.
func ValidName(name string) bool { return nameRE.MatchString(name) }

var (
	mu       sync.Mutex
	registry = map[string]Emitter{}
)

// Register adds an emitter; emitter packages call it from init.
func Register(e Emitter) {
	mu.Lock()
	defer mu.Unlock()
	registry[e.Name()] = e
}

// Get returns the registered emitter with the given name.
func Get(name string) (Emitter, error) {
	mu.Lock()
	defer mu.Unlock()
	if e, ok := registry[name]; ok {
		return e, nil
	}
	names := make([]string, 0, len(registry))
	for n := range registry {
		names = append(names, n)
	}
	sort.Strings(names)
	return nil, fmt.Errorf("unknown harness %q (available: %v)", name, names)
}

// Detect returns the registered emitters that recognize the project in
// projectDir, sorted by name.
func Detect(projectDir string) []Emitter {
	mu.Lock()
	all := make([]Emitter, 0, len(registry))
	for _, e := range registry {
		all = append(all, e)
	}
	mu.Unlock()
	var found []Emitter
	for _, e := range all {
		if e.Detect(projectDir) {
			found = append(found, e)
		}
	}
	sort.Slice(found, func(i, j int) bool { return found[i].Name() < found[j].Name() })
	return found
}

// IsDir reports whether path is a directory; a helper for Detect rules.
func IsDir(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}

// IsFile reports whether path is a regular file; a helper for Detect rules.
func IsFile(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.Mode().IsRegular()
}

// Merge applies entries to servers (the harness's server table) in place:
// it rejects invalid names and foreign entries (an entry that already points
// at the very endpoint to write is keyhole's, recorded or not), removes stale managed names,
// and sets build(entry) for each entry. It returns the sorted managed names.
// On error servers is unchanged.
func Merge(servers map[string]any, path string, entries []Entry, previouslyManaged []string, force bool, build func(Entry) any) ([]string, error) {
	prev := make(map[string]bool, len(previouslyManaged))
	for _, n := range previouslyManaged {
		prev[n] = true
	}
	seen := map[string]bool{}
	for _, e := range entries {
		if !ValidName(e.Name) {
			return nil, fmt.Errorf("invalid server name %q", e.Name)
		}
		if seen[e.Name] {
			return nil, fmt.Errorf("duplicate server name %q", e.Name)
		}
		seen[e.Name] = true
		if old, exists := servers[e.Name]; exists && !prev[e.Name] && !force && !isEndpoint(old, e.URL) {
			return nil, ForeignEntry(e.Name, path)
		}
	}
	for n := range prev {
		if !seen[n] {
			delete(servers, n)
		}
	}
	managed := make([]string, 0, len(entries))
	for _, e := range entries {
		servers[e.Name] = build(e)
		managed = append(managed, e.Name)
	}
	sort.Strings(managed)
	return managed, nil
}

// isEndpoint reports whether a server entry has exactly this url. Every
// harness so far calls the field "url".
func isEndpoint(entry any, url string) bool {
	m, ok := entry.(map[string]any)
	if !ok {
		return false
	}
	got, ok := m["url"].(string)
	return ok && got == url
}

// WriteFileAtomic writes data to path (mode 0600) through a temp file in the
// same directory and a rename (a symlink at path is followed, so its target
// is replaced), creating the parent directory with 0700. It
// does nothing when the file already holds exactly data.
func WriteFileAtomic(path string, data []byte) error {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	if old, err := os.ReadFile(path); err == nil && string(old) == string(data) {
		return nil
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".keyhole-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	fail := func(err error) error {
		_ = tmp.Close()
		_ = os.Remove(name)
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		return fail(err)
	}
	if _, err := tmp.Write(data); err != nil {
		return fail(err)
	}
	if err := tmp.Sync(); err != nil {
		return fail(err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		_ = os.Remove(name)
		return err
	}
	return nil
}
