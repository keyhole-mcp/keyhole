// Package subst parses and expands ${scheme:ref} secret references.
//
// Only explicit schemes are accepted; a bare ${NAME} is an error. "$${" is an
// escape for a literal "${". Expansion is single pass: looked-up values are
// never re-scanned. Errors never contain looked-up values.
package subst

import (
	"fmt"
	"slices"
	"strings"
)

// KnownSchemes lists the supported reference schemes.
var KnownSchemes = []string{"op", "op-env", "keyring"}

// Ref is a parsed reference. For ${op://V/I/f}, Scheme is "op" and Path is the
// whole "op://V/I/f".
type Ref struct {
	Scheme, Path string
}

// String renders the reference in its source form.
func (r Ref) String() string {
	if r.Scheme == "op" {
		return "${" + r.Path + "}"
	}
	return "${" + r.Scheme + ":" + r.Path + "}"
}

// scan walks s left to right and calls emit for literal text and ref for each
// reference.
func scan(s string, lit func(string), ref func(Ref) error) error {
	i := 0
	for i < len(s) {
		j := strings.IndexByte(s[i:], '$')
		if j < 0 {
			lit(s[i:])
			return nil
		}
		j += i
		lit(s[i:j])
		rest := s[j:]
		switch {
		case strings.HasPrefix(rest, "$${"):
			lit("${")
			i = j + 3
		case strings.HasPrefix(rest, "${"):
			end := strings.IndexByte(rest, '}')
			if end < 0 {
				return fmt.Errorf("unterminated ${ at offset %d", j)
			}
			r, err := parseBody(rest[2:end])
			if err != nil {
				return err
			}
			if err := ref(r); err != nil {
				return err
			}
			i = j + end + 1
		default:
			lit("$")
			i = j + 1
		}
	}
	return nil
}

func parseBody(body string) (Ref, error) {
	if strings.HasPrefix(body, "op://") {
		if len(body) == len("op://") {
			return Ref{}, fmt.Errorf("empty path in reference %q", "${"+body+"}")
		}
		return Ref{Scheme: "op", Path: body}, nil
	}
	scheme, path, ok := strings.Cut(body, ":")
	if !ok {
		return Ref{}, fmt.Errorf("reference %q has no scheme; bare variables are not allowed (use one of %s)",
			"${"+body+"}", strings.Join(KnownSchemes, ", "))
	}
	if scheme == "op" {
		return Ref{}, fmt.Errorf("op references must be written ${op://Vault/Item/field}, got %q", "${"+body+"}")
	}
	if !slices.Contains(KnownSchemes, scheme) {
		return Ref{}, fmt.Errorf("unknown scheme %q in reference %q", scheme, "${"+body+"}")
	}
	if path == "" {
		return Ref{}, fmt.Errorf("empty path in reference %q", "${"+body+"}")
	}
	return Ref{Scheme: scheme, Path: path}, nil
}

// Parse returns the unique references in s in order of first appearance.
func Parse(s string) ([]Ref, error) {
	var refs []Ref
	err := scan(s, func(string) {}, func(r Ref) error {
		if !slices.Contains(refs, r) {
			refs = append(refs, r)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return refs, nil
}

// Expand replaces every reference in s with the value returned by lookup.
// Repeated identical references are looked up once. A lookup error aborts
// expansion and is returned unchanged, so lookup must name the reference
// (never the value) itself.
func Expand(s string, lookup func(Ref) (string, error)) (string, error) {
	var b strings.Builder
	cache := map[Ref]string{}
	err := scan(s, func(t string) { b.WriteString(t) }, func(r Ref) error {
		v, ok := cache[r]
		if !ok {
			var err error
			if v, err = lookup(r); err != nil {
				return err
			}
			cache[r] = v
		}
		b.WriteString(v)
		return nil
	})
	if err != nil {
		return "", err
	}
	return b.String(), nil
}
