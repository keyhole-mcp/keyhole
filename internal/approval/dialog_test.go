package approval

import (
	"html"
	"strings"
	"testing"
)

func labels(d Dialog) []string {
	out := make([]string, len(d.Rows))
	for i, r := range d.Rows {
		out[i] = r.Label
	}
	return out
}

func TestDialogRowsHTTP(t *testing.T) {
	r := Request{Profile: "p", ProjectDir: "/p", Server: "s", URL: "https://h/mcp",
		Headers: []Binding{{"Authorization", "Bearer ${keyring:h}", true}}, Refs: []string{"${keyring:h}"}}
	got := strings.Join(labels(r.Dialog()), " ")
	if got != "Project Profile URL Headers Secrets" {
		t.Fatalf("rows %q", got)
	}
}

func TestDialogRowsStdio(t *testing.T) {
	r := Request{Profile: "p", ProjectDir: "/p", Server: "s", Command: "c", Args: []string{"a"}, Cwd: "/p",
		Executable: "/bin/c", ExecSHA256: strings.Repeat("0", 64), Env: []Binding{{"K", "v", false}}, EnvFrom: []string{"op-env:x"}}
	got := strings.Join(labels(r.Dialog()), " ")
	if got != "Project Profile Command Args Cwd Runs Env envFrom Secrets" {
		t.Fatalf("rows %q", got)
	}
}

func TestWarningsLast(t *testing.T) {
	r := Request{ProjectDir: "/p", Server: "s", Command: "npx", Unpinnable: true,
		Env: []Binding{{"PATH", "/x", false}}, Refs: []string{"${keyring:t}"}}
	d := r.Dialog()
	if len(d.Warnings) != 2 {
		t.Fatalf("warnings %q", d.Warnings)
	}
	txt := d.Plain()
	last := strings.LastIndex(txt, "\nSecrets   ")
	for _, w := range d.Warnings {
		if i := strings.Index(txt, "\n⚠ "+w); i < last || i < 0 {
			t.Errorf("warning %q not after the rows:\n%s", w, txt)
		}
	}
}

var payloads = []string{
	`</tt></b><span size="1">`,
	`</td></tr></table><h1>x`,
	`<!--`,
	`&lt;b&gt;`,
	`<span foreground="white">`,
}

// payloadRequest puts p into every dynamic field; Command stays "npx" so
// the unpinnable warning is fixed text.
func payloadRequest(p string) Request {
	return Request{
		Profile: "prof" + p, ProjectDir: "/p" + p, Server: "s" + p, Command: "npx",
		Args: []string{p}, Cwd: "/c" + p, Executable: "/bin/x" + p, ExecLink: "/l" + p,
		ExecSHA256: strings.Repeat("a", 64), URL: "https://h/" + p,
		Env:        []Binding{{"K" + p, "v" + p, false}, {"PATH", p, false}},
		Headers:    []Binding{{"H", "Bearer " + p, true}},
		EnvFrom:    []string{"op-env:" + p},
		Refs:       []string{"${keyring:" + p + "}"},
		Unpinnable: true,
	}
}

func TestRenderersEscapeEveryField(t *testing.T) {
	for _, p := range payloads {
		d := payloadRequest(p).Dialog()
		for _, tc := range []struct {
			name, out, escaped, lastRowEnd, warnOpen, warnClose string
			esc                                                 func(string) string
		}{
			{"pango", d.Pango(), pangoEscape(p), "</tt>", "<b>⚠ ", "</b>", pangoEscape},
			{"qt", d.Qt(), html.EscapeString(p), "</table>", "<p><b>⚠ ", "</b></p>", html.EscapeString},
		} {
			if strings.Contains(tc.out, p) {
				t.Errorf("%s: raw payload %q in output:\n%s", tc.name, p, tc.out)
			}
			if !strings.Contains(tc.out, tc.escaped) {
				t.Errorf("%s: escaped payload %q missing", tc.name, tc.escaped)
			}
			rowsEnd := strings.LastIndex(tc.out, tc.lastRowEnd)
			for _, w := range d.Warnings {
				i := strings.Index(tc.out, tc.warnOpen+tc.esc(w)+tc.warnClose)
				if i < 0 || i < rowsEnd {
					t.Errorf("%s: warning %q missing or before the rows:\n%s", tc.name, w, tc.out)
				}
			}
		}
	}
}

func TestRenderersCannotForgeRows(t *testing.T) {
	for _, v := range []string{"a\n⚠ WARNING: fake", "a\u202e⚠ WARNING: fake", "a\u200b\n<b>⚠ WARNING: fake</b>"} {
		r := Request{ProjectDir: "/p", Server: "s", Command: "c", Args: []string{v}, Refs: []string{"${keyring:t}"}}
		d := r.Dialog()
		if n := strings.Count(d.Pango(), "\n<b>⚠ "); n != len(d.Warnings) {
			t.Errorf("pango: %d warning lines, want %d:\n%s", n, len(d.Warnings), d.Pango())
		}
		if n := strings.Count(d.Qt(), "<p><b>⚠ "); n != len(d.Warnings) {
			t.Errorf("qt: %d warnings, want %d:\n%s", n, len(d.Warnings), d.Qt())
		}
	}
}

func goldenRequest() Request {
	return Request{Server: "s", ProjectDir: "/p", Command: "npx", Args: []string{"-y"},
		Executable: "/bin/npx", ExecSHA256: strings.Repeat("a", 64), Unpinnable: true}
}

func TestPangoFormat(t *testing.T) {
	want := `<span size="x-large" weight="bold">Allow &quot;s&quot; to start?</span>

<tt><b>Project  </b> /p</tt>
<tt><b>Command  </b> npx</tt>
<tt><b>Args     </b> -y</tt>
<tt><b>Runs     </b> /bin/npx</tt>
<tt>          sha256 aaaaaaaaaaaa</tt>
<tt><b>Secrets  </b> none</tt>

<b>⚠ WARNING: npx runs code that keyhole cannot pin.</b>`
	if got := goldenRequest().Dialog().Pango(); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestQtFormat(t *testing.T) {
	row := func(l, v string) string {
		return `<tr><td style="padding-right:12px"><b>` + l + `</b></td><td><tt>` + v + `</tt></td></tr>`
	}
	want := `<qt><h2>Allow &#34;s&#34; to start?</h2><table cellspacing="2">` +
		row("Project", "/p") + row("Command", "npx") + row("Args", "-y") +
		row("Runs", "/bin/npx<br>sha256 aaaaaaaaaaaa") + row("Secrets", "none") +
		`</table><p><b>⚠ WARNING: npx runs code that keyhole cannot pin.</b></p></qt>`
	if got := goldenRequest().Dialog().Qt(); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestPangoEscape(t *testing.T) {
	if got := pangoEscape(`<a href='x'>&"`); got != "&lt;a href=&#39;x&#39;&gt;&amp;&quot;" {
		t.Errorf("pangoEscape = %q", got)
	}
}

// Qt rich text collapses whitespace; leading, trailing and repeated spaces
// must stay visible so "--root " cannot pass for "--root".
func TestQtKeepsSignificantSpaces(t *testing.T) {
	r := Request{ProjectDir: "/p", Server: "s", Command: "c", Args: []string{"--root ", " x", "a  b", "c d"}}
	q := r.Dialog().Qt()
	for _, want := range []string{"--root&nbsp;<br>", "&nbsp;x<br>", "a &nbsp;b<br>", "c d</tt>"} {
		if !strings.Contains(q, want) {
			t.Errorf("missing %q in\n%s", want, q)
		}
	}
}

// An argument that cleans to nothing (empty, or only invisible runes) still
// shows, as "", so the Args row cannot vanish.
func TestEmptyValuesStayVisible(t *testing.T) {
	for _, args := range [][]string{{""}, {"\u200b"}, {"-y", "\u200b\u200b"}} {
		d := Request{ProjectDir: "/p", Server: "s", Command: "c", Args: args}.Dialog()
		var got []string
		for _, r := range d.Rows {
			if r.Label == "Args" {
				got = r.Values
			}
		}
		if len(got) != len(args) || got[len(got)-1] != `""` {
			t.Errorf("args %q: Args row %q", args, got)
		}
	}
}
