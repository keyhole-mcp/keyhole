package approval

import (
	"fmt"
	"html"
	"strings"
)

// Row is one labelled line group of the approval dialog. Label is fixed
// text; every value is already cleaned (see clean) and is one display line.
type Row struct {
	Label  string
	Values []string
}

// Dialog is the approval prompt as a headline, label/value rows and
// warnings. Request.Dialog cleans every dynamic part once; renderers
// (Plain, Pango, Qt, macDetails) only escape or lay out for their format.
// Warnings follow the rows, except in macDetails, which puts them first so
// they show without scrolling.
type Dialog struct {
	Headline string
	Rows     []Row
	Warnings []string
}

// builder accumulates a Dialog and counts hidden content.
type builder struct {
	d      Dialog
	more   int // list items left out
	longer int // values truncated
}

func (b *builder) clean(s string) string {
	out, cut := clean(s)
	if cut {
		b.longer++
	}
	return out
}

// row adds a row unless it has no non-empty value.
func (b *builder) row(label string, values ...string) {
	for _, v := range values {
		if v != "" {
			b.d.Rows = append(b.d.Rows, Row{Label: label, Values: values})
			return
		}
	}
}

// list cleans items, keeping at most maxListLines and a "… (+N more)" line.
// An item that cleans to nothing shows as "".
func (b *builder) list(items []string) []string {
	var out []string
	for i, it := range items {
		if i == maxListLines {
			b.more += len(items) - maxListLines
			out = append(out, fmt.Sprintf("… (+%d more)", len(items)-maxListLines))
			break
		}
		v := b.clean(it)
		if v == "" {
			v = `""` // empty, or only invisible runes: still shown
		}
		out = append(out, v)
	}
	return out
}

func bindingItems(bs []Binding) []string {
	items := make([]string, len(bs))
	for i, b := range bs {
		if b.Secret {
			items[i] = b.Name + " ← " + b.Display
		} else {
			items[i] = b.Name + "=" + b.Display
		}
	}
	return items
}

// Dialog builds the prompt shown to the user. All dynamic parts are reduced
// to printable characters and truncated so they cannot spoof or hide the
// warnings.
func (r Request) Dialog() Dialog {
	var b builder
	with := ""
	if len(r.Refs) > 0 {
		with = " with secrets"
	}
	b.d.Headline = "Allow " + quote(b.clean(r.Server)) + " to start" + with + "?"
	b.row("Project", b.clean(r.ProjectDir))
	b.row("Profile", b.clean(r.Profile))
	if r.URL != "" {
		b.row("URL", b.clean(r.URL))
	}
	if r.Command != "" {
		b.row("Command", b.clean(r.Command))
		b.row("Args", b.list(r.Args)...)
		b.row("Cwd", b.clean(r.Cwd))
		sum := r.ExecSHA256
		if len(sum) > 12 {
			sum = sum[:12]
		}
		runs := []string{b.clean(r.Executable)}
		if r.ExecLink != "" {
			runs = []string{b.clean(r.ExecLink), "→ " + runs[0]}
		}
		b.row("Runs", append(runs, "sha256 "+b.clean(sum))...)
	}
	b.row("Env", b.list(bindingItems(r.Env))...)
	b.row("Headers", b.list(bindingItems(r.Headers))...)
	from := make([]string, len(r.EnvFrom))
	for i, e := range r.EnvFrom {
		from[i] = "← " + e
	}
	b.row("envFrom", b.list(from)...)
	if len(r.Refs) == 0 {
		b.row("Secrets", "none")
	} else {
		b.row("Secrets", b.list(r.Refs)...)
	}

	warn := func(s string) { b.d.Warnings = append(b.d.Warnings, s) }
	danger := 0
	for _, e := range r.Env {
		if !dangerousEnv(e.Name) {
			continue
		}
		if danger++; danger <= maxEnvWarnings {
			warn("WARNING: env " + b.clean(e.Name) + " can change what code runs")
		}
	}
	if danger > maxEnvWarnings {
		warn(fmt.Sprintf("WARNING: %d more env vars can change what code runs", danger-maxEnvWarnings))
	}
	if r.Unpinnable {
		warn("WARNING: " + b.clean(r.Command) + " runs code that keyhole cannot pin.")
	}
	if b.more > 0 || b.longer > 0 {
		warn(fmt.Sprintf("WARNING: some arguments or values are hidden (%d more / long values)", b.more))
	}
	return b.d
}

// DialogText is the dialog as plain text (Dialog().Plain()).
func (r Request) DialogText() string { return r.Dialog().Plain() }

// labelWidth aligns the values of Plain and Pango.
const labelWidth = 9

// Plain renders the dialog as plain text: the headline, a blank line, the
// rows with aligned values, a blank line and the warnings, each prefixed
// with "⚠ ".
func (d Dialog) Plain() string {
	var s strings.Builder
	s.WriteString(d.Headline + "\n")
	indent := strings.Repeat(" ", labelWidth+1)
	for _, r := range d.Rows {
		for i, v := range r.Values {
			if i == 0 {
				fmt.Fprintf(&s, "\n%-*s %s", labelWidth, r.Label, v)
			} else {
				s.WriteString("\n" + indent + v)
			}
		}
	}
	if len(d.Warnings) > 0 {
		s.WriteString("\n")
	}
	for _, w := range d.Warnings {
		s.WriteString("\n⚠ " + w)
	}
	return s.String()
}

var pangoReplacer = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "'", "&#39;", `"`, "&quot;")

// pangoEscape escapes s for Pango markup (zenity).
func pangoEscape(s string) string { return pangoReplacer.Replace(s) }

// Pango renders the dialog as Pango markup for zenity: a large bold
// headline, monospace rows with bold labels, and bold warnings after the
// rows. Every part is escaped; values never contain a newline (clean).
func (d Dialog) Pango() string {
	var s strings.Builder
	s.WriteString(`<span size="x-large" weight="bold">` + pangoEscape(d.Headline) + "</span>\n")
	indent := strings.Repeat(" ", labelWidth+1)
	for _, r := range d.Rows {
		for i, v := range r.Values {
			if i == 0 {
				fmt.Fprintf(&s, "\n<tt><b>%-*s</b> %s</tt>", labelWidth, pangoEscape(r.Label), pangoEscape(v))
			} else {
				s.WriteString("\n<tt>" + indent + pangoEscape(v) + "</tt>")
			}
		}
	}
	if len(d.Warnings) > 0 {
		s.WriteString("\n")
	}
	for _, w := range d.Warnings {
		s.WriteString("\n<b>⚠ " + pangoEscape(w) + "</b>")
	}
	return s.String()
}

// Qt renders the dialog as Qt rich text for kdialog: an h2 headline, a
// table of bold labels and monospace values, and bold warning paragraphs
// after the table. Every part is escaped with html.EscapeString.
func (d Dialog) Qt() string {
	var s strings.Builder
	s.WriteString("<qt><h2>" + html.EscapeString(d.Headline) + `</h2><table cellspacing="2">`)
	for _, r := range d.Rows {
		vs := make([]string, len(r.Values))
		for i, v := range r.Values {
			vs[i] = qtSpaces(html.EscapeString(v))
		}
		s.WriteString(`<tr><td style="padding-right:12px"><b>` + html.EscapeString(r.Label) + `</b></td><td><tt>` +
			strings.Join(vs, "<br>") + "</tt></td></tr>")
	}
	s.WriteString("</table>")
	for _, w := range d.Warnings {
		s.WriteString("<p><b>⚠ " + html.EscapeString(w) + "</b></p>")
	}
	return s.String() + "</qt>"
}

// qtSpaces keeps leading, trailing and repeated spaces visible in Qt rich
// text, which collapses whitespace, by turning them into &nbsp;. Single
// spaces between words stay breakable.
func qtSpaces(s string) string {
	if !strings.Contains(s, " ") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == ' ' && (i == 0 || i == len(s)-1 || s[i-1] == ' ') {
			b.WriteString("&nbsp;")
		} else {
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

func quote(s string) string { return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"` }
