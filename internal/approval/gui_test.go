package approval

import (
	"slices"
	"strings"
	"testing"
)

func TestKdialogArgsUseQt(t *testing.T) {
	d := goldenRequest().Dialog()
	k := kdialogArgs(d)
	want := []string{"--title", "keyhole", "--warningyesno", d.Qt(), "--yes-label", "Allow", "--no-label", "Deny"}
	if !slices.Equal(k, want) {
		t.Fatalf("kdialog args %q", k)
	}
}

func TestZenityArgsUseMarkup(t *testing.T) {
	d := goldenRequest().Dialog()
	z := zenityArgs(d)
	want := []string{"--question", "--title=keyhole", "--icon-name=dialog-warning", "--no-wrap", "--default-cancel",
		"--ok-label=Allow", "--cancel-label=Deny", "--text=" + d.Pango()}
	if !slices.Equal(z, want) {
		t.Fatalf("zenity args %q", z)
	}
}

func TestOsascriptAlertArgs(t *testing.T) {
	d := goldenRequest().Dialog()
	args := osascriptArgs(d)
	_, details, _ := strings.Cut(d.Plain(), "\n\n")
	want := []string{
		"-e", "on run argv",
		"-e", `display alert (item 1 of argv) message (item 2 of argv) as warning buttons {"Deny","Allow"} default button "Deny" cancel button "Deny"`,
		"-e", "end run",
		"--", d.Headline, details,
	}
	if !slices.Equal(args, want) {
		t.Fatalf("osascript args %q", args)
	}
	if !strings.HasPrefix(details, "Project   /p") || !strings.Contains(details, "⚠ WARNING: npx runs code") {
		t.Fatalf("details %q", details)
	}
}

func TestOsascriptArgsNeverInterpolate(t *testing.T) {
	evil := `evil" & do shell script "id`
	d := Request{ProjectDir: evil, Server: evil, Command: "c"}.Dialog()
	args := osascriptArgs(d)
	if args[len(args)-3] != "--" {
		t.Fatalf("%q", args)
	}
	for _, a := range args[:len(args)-2] {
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
	d := goldenRequest().Dialog()
	if z := zenityArgs(d); !slices.Contains(z, "--default-cancel") || !slices.Contains(z, "--cancel-label=Deny") || slices.Contains(z, "--no-markup") {
		t.Fatalf("%q", z)
	}
	if a := osascriptArgs(d); !strings.Contains(a[3], `default button "Deny" cancel button "Deny"`) {
		t.Fatalf("%q", a)
	}
}
