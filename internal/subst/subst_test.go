package subst

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	tests := []struct {
		in   string
		want []Ref
		err  string
	}{
		{in: "x ${keyring:a} ${op://V/I/f}", want: []Ref{{"keyring", "a"}, {"op", "op://V/I/f"}}},
		{in: "${op-env:dev/TOKEN}", want: []Ref{{"op-env", "dev/TOKEN"}}},
		{in: "${keyring:a}${keyring:a}", want: []Ref{{"keyring", "a"}}},
		{in: "$${keyring:a}", want: nil},
		{in: "a $ b $$ c", want: nil},
		{in: "${HOME}", err: "scheme"},
		{in: "${vault:x}", err: `unknown scheme "vault"`},
		{in: "${keyring:a", err: "unterminated"},
		{in: "${keyring:}", err: "empty path"},
		{in: "${op://}", err: "empty path"},
		{in: "${op:foo}", err: "op references must be written"},
		{in: "${op:/x}", err: "op references must be written"},
	}
	for _, tc := range tests {
		got, err := Parse(tc.in)
		if tc.err != "" {
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Errorf("Parse(%q) err = %v, want containing %q", tc.in, err, tc.err)
			}
			continue
		}
		if err != nil || !slices.Equal(got, tc.want) {
			t.Errorf("Parse(%q) = %v, %v; want %v", tc.in, got, err, tc.want)
		}
	}
}

func TestExpand(t *testing.T) {
	lookup := func(r Ref) (string, error) {
		if r == (Ref{"keyring", "t"}) {
			return "abc", nil
		}
		return "", errors.New("missing")
	}
	for in, want := range map[string]string{
		"Bearer ${keyring:t}": "Bearer abc",
		"$${x}":               "${x}",
		"$${keyring:t}":       "${keyring:t}",
		"a$b$$c":              "a$b$$c",
	} {
		got, err := Expand(in, lookup)
		if err != nil || got != want {
			t.Errorf("Expand(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := Expand("${keyring:zz}", lookup); err == nil || !strings.Contains(err.Error(), "keyring:zz") {
		t.Errorf("lookup error should name the reference, got %v", err)
	}
}

func TestExpandSinglePass(t *testing.T) {
	const val = "${keyring:other}\n$=x"
	calls := 0
	got, err := Expand("${keyring:t}", func(Ref) (string, error) { calls++; return val, nil })
	if err != nil || got != val || calls != 1 {
		t.Fatalf("got %q, %v, calls=%d", got, err, calls)
	}
}
