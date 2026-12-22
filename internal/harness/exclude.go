package harness

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Excluded says where EnsureExcluded looked. Root is empty when the file is
// not in a git work tree or git is not installed.
type Excluded struct {
	Root        string // the work tree's top-level directory
	ExcludeFile string // the repository's info/exclude file
}

// EnsureExcluded makes sure the git repository whose work tree contains
// path ignores it, by adding it to that repository's info/exclude. That
// file is local to the clone and never committed, so a repository other
// than the project is not changed for its other users. It reports whether
// it changed the file. If git tracks path it also returns an error matching
// ErrTracked. path need not exist yet.
func EnsureExcluded(path string) (Excluded, bool, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return Excluded{}, false, err
	}
	// git needs an existing directory; the file's own may not exist yet.
	dir := filepath.Dir(abs)
	for {
		if fi, err := os.Stat(dir); err == nil && fi.IsDir() {
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return Excluded{}, false, err
	}
	rest, err := filepath.Rel(dir, abs)
	if err != nil {
		return Excluded{}, false, err
	}

	// git reports the directory's place in the work tree itself, so the
	// path's spelling (case on a case-insensitive file system) is git's.
	out, _, skip, err := gitOutput(realDir, "rev-parse", "--show-toplevel", "--show-prefix")
	if err != nil || skip {
		return Excluded{}, false, err
	}
	top, prefix, _ := strings.Cut(strings.TrimSuffix(out, "\n"), "\n")
	rel := prefix + filepath.ToSlash(rest)
	if strings.ContainsAny(rel, "\n\r") {
		return Excluded{}, false, fmt.Errorf("%q cannot be written as a git ignore pattern", path)
	}
	out, _, _, err = gitOutput(top, "rev-parse", "--git-path", "info/exclude")
	if err != nil {
		return Excluded{}, false, err
	}
	ex := strings.TrimSpace(out)
	if !filepath.IsAbs(ex) {
		ex = filepath.Join(top, ex)
	}
	res := Excluded{Root: top, ExcludeFile: filepath.Clean(ex)}

	ignored, _, err := gitIgnored(top, rel)
	if err != nil {
		return res, false, err
	}
	changed := false
	if !ignored {
		data, err := os.ReadFile(res.ExcludeFile)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return res, false, err
		}
		line := "/" + escapePattern(rel)
		// Already there means a negation rule wins; do not add it again.
		if !slices.Contains(strings.Split(string(data), "\n"), line) {
			if len(data) > 0 && !bytes.HasSuffix(data, []byte("\n")) {
				data = append(data, '\n')
			}
			data = append(data, line+"\n"...)
			if err := os.MkdirAll(filepath.Dir(res.ExcludeFile), 0o755); err != nil { //nolint:gosec // G301: .git/info, git's own default mode
				return res, false, err
			}
			if err := os.WriteFile(res.ExcludeFile, data, 0o644); err != nil { //nolint:gosec // G306: git's default mode for info/exclude; holds no secrets
				return res, false, err
			}
			changed = true
		}
		// A negation rule in a .gitignore takes precedence over info/exclude.
		if still, _, err := gitIgnored(top, rel); err != nil {
			return res, changed, err
		} else if !still {
			return res, changed, fmt.Errorf("%s is still not ignored after adding it to %s; a negation rule (!) in that repository's .gitignore overrides it", path, res.ExcludeFile)
		}
	}
	tracked, _, err := gitTracked(top, rel)
	if err != nil {
		return res, changed, err
	}
	if tracked {
		return res, changed, fmt.Errorf("%w: %s contains an endpoint token; run `git -C %s rm --cached %s`", ErrTracked, path, top, rel)
	}
	return res, changed, nil
}

// escapePattern makes a path match only itself as a gitignore pattern.
func escapePattern(p string) string {
	var b strings.Builder
	for _, r := range p {
		if strings.ContainsRune(`\*?[ `, r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}
