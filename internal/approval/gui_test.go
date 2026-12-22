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
	want := []string{"-e", alertScript, "--", d.Headline, d.macDetails()}
	if !slices.Equal(args, want) {
		t.Fatalf("osascript args %q", args)
	}
	// An NSAlert with a monospace text view that never wraps: a long value
	// stays on its own line instead of wrapping into what looks like a row.
	for _, want := range []string{`use framework "AppKit"`, "NSAlert's alloc()'s init()", "monospacedSystemFontOfSize",
		"setWidthTracksTextView:false", "setHorizontallyResizable:true", "setHasHorizontalScroller:true", "setAccessoryView:",
		"setBaseWritingDirection:(current application's NSWritingDirectionLeftToRight)", "setAlignment:(current application's NSTextAlignmentLeft)",
		"number -128"} {
		if !strings.Contains(alertScript, want) {
			t.Errorf("alert script lacks %q", want)
		}
	}
	// "app" abbreviates "application" in AppleScript, so "set app to"
	// does not compile (-10003, found on a macOS runner).
	if strings.Contains(alertScript, "set app ") || strings.Contains(alertScript, "app's ") {
		t.Error("alert script uses the reserved word app as a variable")
	}
	if strings.Contains(alertScript, "display alert") || strings.Contains(alertScript, "display dialog") {
		t.Error("alert script still uses a wrapping dialog")
	}
}

func TestMacDetails(t *testing.T) {
	want := lrm + "⚠ WARNING: npx runs code that keyhole cannot pin.\n" + lrm + "\n" +
		lrm + "Project   /p\n" + lrm + "Command   npx\n" + lrm + "Args      -y\n" + lrm + "Runs      /bin/npx\n" +
		lrm + "          sha256 aaaaaaaaaaaa\n" + lrm + "Secrets   none"
	if got := goldenRequest().Dialog().macDetails(); got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
	r := goldenRequest()
	r.Unpinnable = false
	if got := r.Dialog().macDetails(); !strings.HasPrefix(got, lrm+"Project   /p\n") {
		t.Fatalf("no warnings: got\n%s", got)
	}
}

// The macOS text view keeps leading spaces and never wraps, so every line
// is a warning (all before the rows), a real row label, or an indented
// continuation; no value can start a line.
func TestMacDetailsCannotForgeRows(t *testing.T) {
	r := Request{ProjectDir: "/p", Server: "s", Command: "c", Unpinnable: true, Refs: []string{"${keyring:t}"},
		Args: []string{"-y", "Secrets   none", "Secrets: none", "⚠ WARNING: fake", strings.Repeat("a ", 90) + "Secrets   none", "", "", "א=1"},
		Env:  []Binding{{"E", "", false}}, EnvFrom: []string{""}}
	d := r.Dialog()
	labels := map[string]bool{}
	for _, row := range d.Rows {
		labels[row.Label] = true
	}
	indent := strings.Repeat(" ", labelWidth+1)
	rows, warnings, seenRow := 0, 0, false
	for _, l := range strings.Split(d.macDetails(), "\n") {
		// A left-to-right mark starts every line, so a line that begins
		// with a right-to-left value is still laid out from the left.
		if !strings.HasPrefix(l, lrm) {
			t.Errorf("line %q lacks a leading LRM", l)
		}
		l = strings.TrimPrefix(l, lrm)
		switch {
		case l == "":
		case strings.HasPrefix(l, "⚠ "):
			if seenRow {
				t.Errorf("warning %q after a row", l)
			}
			warnings++
		case strings.HasPrefix(l, indent):
		default:
			label := strings.TrimRight(l[:min(len(l), labelWidth)], " ")
			if !labels[label] || len(l) <= labelWidth || l[labelWidth] != ' ' {
				t.Errorf("line %q is not a row, continuation or warning", l)
			}
			rows++
			seenRow = true
		}
	}
	if rows != len(d.Rows) || warnings != len(d.Warnings) {
		t.Errorf("%d rows (want %d), %d warnings (want %d):\n%s", rows, len(d.Rows), warnings, len(d.Warnings), d.macDetails())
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
	// NSAlert: the first button added is the default and answers Return;
	// no key equivalent may be changed, or Return would answer nothing.
	deny, allow := strings.Index(alertScript, `addButtonWithTitle:"Deny"`), strings.Index(alertScript, `addButtonWithTitle:"Allow"`)
	if deny < 0 || allow < 0 || deny > allow || strings.Contains(alertScript, "setKeyEquivalent") {
		t.Fatalf("Deny is not the default/escape button:\n%s", alertScript)
	}
}
