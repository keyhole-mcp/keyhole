package approval

import (
	"slices"
	"strings"
	"testing"
)

func TestKdialogTextEscapes(t *testing.T) {
	got := kdialogText("a <b>bold</b> & <img src=x>\nline2")
	if strings.Contains(got, "<b>") || strings.Contains(got, "<img") {
		t.Fatalf("unescaped markup: %q", got)
	}
	if !strings.Contains(got, "&lt;b&gt;") || !strings.Contains(got, "&amp;") || !strings.Contains(got, "<br>") {
		t.Fatalf("got %q", got)
	}
}

func TestOsascriptArgsNeverInterpolate(t *testing.T) {
	msg := `evil" & do shell script "id`
	args := osascriptArgs(msg)
	if args[len(args)-1] != msg || args[len(args)-2] != "--" {
		t.Fatalf("%q", args)
	}
	for _, a := range args[:len(args)-1] {
		if strings.Contains(a, "evil") {
			t.Fatalf("message interpolated: %q", a)
		}
	}
}

func TestParseOsascript(t *testing.T) {
	if ok, err := parseOsascript("button returned:Allow\n", nil); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if ok, err := parseOsascript("button returned:Deny\n", nil); ok || err != nil {
		t.Fatal(ok, err)
	}
	if ok, err := parseOsascript("", &exitErr{"execution error: User canceled. (-128)"}); ok || err != nil {
		t.Fatal(ok, err)
	}
	if _, err := parseOsascript("", &exitErr{"boom"}); err == nil {
		t.Fatal("want error")
	}
}

type exitErr struct{ s string }

func (e *exitErr) Error() string { return e.s }

func TestDefaultButtonIsDeny(t *testing.T) {
	z := zenityArgs("m")
	if !slices.Contains(z, "--default-cancel") || !slices.Contains(z, "--no-markup") || z[len(z)-1] != "--text=m" {
		t.Fatalf("%q", z)
	}
	k := kdialogArgs("m")
	if !slices.Contains(k, "--warningyesno") {
		t.Fatalf("%q", k)
	}
}
