package subst

import (
	"strings"
	"testing"
)

func FuzzExpand(f *testing.F) {
	for _, s := range []string{"", "plain", "${keyring:a}", "$${x}", "${", "$$", "${op://V/I/f}", "${a"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		out, err := Expand(s, func(Ref) (string, error) { return "v", nil })
		if !strings.Contains(s, "${") && (err != nil || out != s) {
			t.Fatalf("Expand(%q) = %q, %v; want unchanged", s, out, err)
		}
	})
}
