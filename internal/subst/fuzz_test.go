package subst

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// marker is the value lookup returns for the n-th reference, followed by
// fuzzer-chosen text. It is plain printable ASCII, so it reads the same in an
// error whether the value was formatted with %s or %q; the closing '>' keeps
// <SECRET1> from matching inside <SECRET10>. Inputs that contain a marker
// themselves are not checked for leaks of it.
func marker(n int) string { return fmt.Sprintf("<SECRET%d>", n) }

var errLookup = errors.New("lookup failed")

// FuzzExpand checks Expand on arbitrary input against Parse and the package
// guarantees:
//   - Expand looks up exactly the references Parse returns, each once, in
//     order, and fails exactly when Parse fails (the approval dialog lists
//     Parse's references, Expand resolves them);
//   - looked-up values are copied verbatim and never scanned again, even when
//     they contain references or escapes (value);
//   - a lookup error is returned unchanged, and no error contains a
//     looked-up value.
func FuzzExpand(f *testing.F) {
	for _, s := range []string{"", "plain", "${keyring:a}", "$${x}", "${", "$$", "${op://V/I/f}", "${a",
		"${keyring:a}${keyring:a}${op-env:b}", "${keyring:a}${", "$$${keyring:a}", "${keyring:a}${nope:b}"} {
		f.Add(s, "${keyring:other}", uint8(255))
		f.Add(s, "$${", uint8(0))
	}
	f.Fuzz(func(t *testing.T, s, value string, failAt uint8) {
		refs, perr := Parse(s)
		var seen []Ref
		var values []string
		out, err := Expand(s, func(r Ref) (string, error) {
			if len(seen) == int(failAt) {
				seen = append(seen, r)
				return "", errLookup
			}
			seen = append(seen, r)
			v := marker(len(values)) + value
			values = append(values, v)
			return v, nil
		})

		if !strings.Contains(s, "${") && (err != nil || out != s) {
			t.Fatalf("Expand(%q) = %q, %v; want unchanged", s, out, err)
		}
		if err != nil {
			if out != "" {
				t.Fatalf("Expand(%q) failed with output %q", s, out)
			}
			for i := range values {
				if m := marker(i); !strings.Contains(s, m) && strings.Contains(err.Error(), m) {
					t.Fatalf("Expand(%q) error contains looked-up value %d: %v", s, i, err)
				}
			}
		}
		switch {
		case perr != nil:
			// Expand may look up the references before the syntax error,
			// but must fail too.
			if err == nil {
				t.Fatalf("Parse(%q) failed (%v) but Expand succeeded", s, perr)
			}
			if len(seen) > 0 && !slices.Equal(seen, refsBefore(s, len(seen))) {
				t.Fatalf("Expand(%q) looked up %v, not a prefix of the references", s, seen)
			}
		case int(failAt) < len(refs):
			if !errors.Is(err, errLookup) || err.Error() != errLookup.Error() {
				t.Fatalf("Expand(%q) = %v; want the lookup error unchanged", s, err)
			}
			if !slices.Equal(seen, refs[:failAt+1]) {
				t.Fatalf("Expand(%q) looked up %v; want %v", s, seen, refs[:failAt+1])
			}
		default:
			if err != nil {
				t.Fatalf("Parse(%q) succeeded but Expand failed: %v", s, err)
			}
			if !slices.Equal(seen, refs) {
				t.Fatalf("Expand(%q) looked up %v; Parse found %v", s, seen, refs)
			}
			for i, v := range values {
				if !strings.Contains(out, v) {
					t.Fatalf("Expand(%q) = %q; missing value %d verbatim", s, out, i)
				}
			}
		}
	})
}

// refsBefore returns the first n unique references in s, scanning only as
// far as it parses.
func refsBefore(s string, n int) []Ref {
	var refs []Ref
	_ = scan(s, func(string) {}, func(r Ref) error {
		if !slices.Contains(refs, r) {
			refs = append(refs, r)
		}
		return nil
	})
	if len(refs) > n {
		refs = refs[:n]
	}
	return refs
}

// FuzzExpandPieces builds an input from well-formed pieces chosen by data, so
// that the fuzzer reaches references and escapes far more often than with
// random strings, and checks Expand's exact output and lookups and Parse's
// result against what the pieces call for.
func FuzzExpandPieces(f *testing.F) {
	for _, d := range []string{"", "\x00abc", "\x02\x03key\x03op/x", "\x01\x01q\x04\x02x\x02x", "\x02\x01}\x03\x00\x05{$:}"} {
		f.Add([]byte(d))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		var in, want strings.Builder
		var wantRefs []Ref
		value := func(r Ref) string { return "<" + r.String() + "$${>" }
		for len(data) > 0 {
			op := data[0] % 5
			data = data[1:]
			n := 0
			if len(data) > 0 {
				n = int(data[0] % 8)
				data = data[1:]
			}
			n = min(n, len(data))
			text := string(data[:n])
			data = data[n:]
			switch op {
			case 0: // literal text without '$'
				lit := strings.ReplaceAll(text, "$", "")
				in.WriteString(lit)
				want.WriteString(lit)
			case 1: // a '$' that starts neither a reference nor an escape
				c := "x"
				if text != "" && text[0] != '$' && text[0] != '{' {
					c = text[:1]
				}
				in.WriteString("$" + c)
				want.WriteString("$" + c)
			case 2: // escape
				in.WriteString("$${")
				want.WriteString("${")
			default: // reference: keyring, op-env or op
				path := strings.ReplaceAll(text, "}", "")
				if path == "" {
					path = "p"
				}
				var r Ref
				switch op {
				case 3:
					r = Ref{Scheme: "keyring", Path: path}
					if len(text)%2 == 1 {
						r.Scheme = "op-env"
					}
				default:
					r = Ref{Scheme: "op", Path: "op://" + path}
				}
				in.WriteString(r.String())
				want.WriteString(value(r))
				if !slices.Contains(wantRefs, r) {
					wantRefs = append(wantRefs, r)
				}
			}
		}
		s := in.String()

		refs, err := Parse(s)
		if err != nil {
			t.Fatalf("Parse(%q): %v", s, err)
		}
		if !slices.Equal(refs, wantRefs) {
			t.Fatalf("Parse(%q) = %v; want %v", s, refs, wantRefs)
		}
		var seen []Ref
		out, err := Expand(s, func(r Ref) (string, error) {
			seen = append(seen, r)
			return value(r), nil
		})
		if err != nil {
			t.Fatalf("Expand(%q): %v", s, err)
		}
		if out != want.String() {
			t.Fatalf("Expand(%q) = %q; want %q", s, out, want.String())
		}
		if !slices.Equal(seen, wantRefs) {
			t.Fatalf("Expand(%q) looked up %v; want %v", s, seen, wantRefs)
		}
	})
}
