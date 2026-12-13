// Package approval gates secret resolution behind a human decision. Approvals
// live in memory only.
package approval

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	"github.com/mahe-fi/keyhole/internal/spec"
	"github.com/mahe-fi/keyhole/internal/subst"
)

const (
	maxLineRunes   = 200
	maxListLines   = 20
	maxEnvWarnings = 3
)

// Binding is one env var or header shown in the dialog. Display is the raw,
// unresolved value: literal text, or text containing reference names. It never
// holds a secret value.
type Binding struct {
	Name    string
	Display string
	Secret  bool // Display contains references
}

// Request describes what the user is asked to approve. Refs holds display
// forms only, never secret values.
type Request struct {
	Profile    string
	ProjectDir string
	Server     string
	SpecHash   string
	Command    string
	Args       []string
	Cwd        string
	Executable string // resolved absolute symlink target, "" for http servers
	ExecLink   string // absolute path before symlink resolution, if different
	ExecSHA256 string // hex sha256 of Executable, "" for http servers
	URL        string // raw (unresolved) url of http servers
	Env        []Binding
	Headers    []Binding
	EnvFrom    []string
	Refs       []string
	Unpinnable bool
	Stdio      bool // a local process; always needs approval
}

// NeedsApproval reports whether the request must pass the gate: every local
// process, and any server that references secrets. Remote servers without
// references have no process and no secrets.
func (r Request) NeedsApproval() bool { return r.Stdio || len(r.Refs) > 0 }

// NewRequest builds the approval request for a server spec, resolving and
// hashing the executable for stdio servers.
func NewRequest(profile, projectDir, name string, s spec.Server) (Request, error) {
	kind, err := s.Kind()
	if err != nil {
		return Request{}, err
	}
	r := Request{Profile: profile, ProjectDir: projectDir, Server: name, SpecHash: s.Hash(),
		Env: bindings(s.Env), Headers: bindings(s.Headers), EnvFrom: append([]string(nil), s.EnvFrom...)}
	for _, ref := range s.Refs() {
		r.Refs = append(r.Refs, ref.String())
	}
	if kind != "stdio" {
		r.URL = s.URL
		return r, nil
	}
	r.Stdio = true
	r.Command = s.Command
	r.Args = append([]string(nil), s.Args...)
	r.Cwd = s.Cwd
	switch {
	case r.Cwd == "":
		r.Cwd = projectDir
	case !filepath.IsAbs(r.Cwd):
		r.Cwd = filepath.Join(projectDir, r.Cwd)
	}
	link, target, err := resolveExecutable(s.Command, r.Cwd)
	if err != nil {
		return Request{}, fmt.Errorf("server %q: %w", name, err)
	}
	sum, err := hashFile(target)
	if err != nil {
		return Request{}, fmt.Errorf("server %q: %w", name, err)
	}
	r.Executable, r.ExecSHA256 = target, sum
	if link != target {
		r.ExecLink = link
	}
	r.Unpinnable = isUnpinnable(filepath.Base(s.Command)) || isUnpinnable(filepath.Base(link)) || isUnpinnable(filepath.Base(target))
	return r, nil
}

func bindings(m map[string]string) []Binding {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]Binding, 0, len(keys))
	for _, k := range keys {
		refs, _ := subst.Parse(m[k])
		out = append(out, Binding{Name: k, Display: m[k], Secret: len(refs) > 0})
	}
	return out
}

// dangerousEnv reports env names that can change which code runs.
func dangerousEnv(k string) bool {
	if strings.HasPrefix(k, "LD_") || strings.HasPrefix(k, "DYLD_") {
		return true
	}
	switch k {
	case "PATH", "NODE_OPTIONS", "NODE_PATH", "PYTHONPATH", "PYTHONSTARTUP", "PYTHONHOME",
		"PERL5LIB", "PERL5OPT", "RUBYOPT", "RUBYLIB", "JAVA_TOOL_OPTIONS", "BASH_ENV", "ENV":
		return true
	}
	return false
}

// dialog accumulates dialog text and tracks hidden content.
type dialog struct {
	b      strings.Builder
	more   int
	longer int
}

func (d *dialog) line(s string) { d.b.WriteString("\n" + s) }

func (d *dialog) clean(s string) string {
	out, cut := clean(s)
	if cut {
		d.longer++
	}
	return out
}

func (d *dialog) list(title string, items []string) {
	if len(items) == 0 {
		return
	}
	if title != "" {
		d.line(title)
	}
	for i, it := range items {
		if i == maxListLines {
			d.more += len(items) - maxListLines
			d.line(fmt.Sprintf("  … (+%d more)", len(items)-maxListLines))
			break
		}
		d.line("  " + d.clean(it))
	}
}

func (d *dialog) bindings(title, prefix string, bs []Binding) {
	items := make([]string, len(bs))
	for i, b := range bs {
		if b.Secret {
			items[i] = prefix + b.Name + " ← " + b.Display
		} else {
			items[i] = prefix + b.Name + "=" + b.Display
		}
	}
	d.list(title, items)
}

// DialogText renders the prompt shown to the user. All dynamic parts are
// reduced to printable characters and truncated so they cannot spoof or hide
// the warning.
func (r Request) DialogText() string {
	var d dialog
	title := " with secrets"
	if len(r.Refs) == 0 {
		title = ""
	}
	d.b.WriteString("keyhole: allow project " + quote(d.clean(r.ProjectDir)) + " to run server " + quote(d.clean(r.Server)) + title + "?")
	d.line("profile: " + d.clean(r.Profile))
	if r.URL != "" {
		d.line("url: " + d.clean(r.URL))
	}
	if r.Command != "" {
		d.line("command: " + d.clean(r.Command))
		d.list("args:", r.Args)
		d.line("cwd: " + d.clean(r.Cwd))
		sum := r.ExecSHA256
		if len(sum) > 12 {
			sum = sum[:12]
		}
		exe := d.clean(r.Executable)
		if r.ExecLink != "" {
			exe = d.clean(r.ExecLink) + " -> " + exe
		}
		d.line("executable: " + exe + " (sha256 " + d.clean(sum) + ")")
	}
	d.bindings("env:", "", r.Env)
	d.bindings("headers:", "header ", r.Headers)
	if len(r.EnvFrom) > 0 {
		items := make([]string, len(r.EnvFrom))
		for i, e := range r.EnvFrom {
			items[i] = "envFrom ← " + e
		}
		d.list("", items)
	}
	if len(r.Refs) == 0 {
		d.line("no secret references")
	} else {
		d.list("secrets:", r.Refs)
	}
	danger := 0
	for _, e := range r.Env {
		if !dangerousEnv(e.Name) {
			continue
		}
		if danger++; danger <= maxEnvWarnings {
			d.line("WARNING: env " + d.clean(e.Name) + " can change what code runs")
		}
	}
	if danger > maxEnvWarnings {
		d.line(fmt.Sprintf("WARNING: %d more env vars can change what code runs", danger-maxEnvWarnings))
	}
	if r.Unpinnable {
		d.line("WARNING: " + d.clean(r.Command) + " runs code that keyhole cannot pin.")
	}
	if d.more > 0 || d.longer > 0 {
		d.line(fmt.Sprintf("WARNING: some arguments or values are hidden (%d more / long values)", d.more))
	}
	return d.b.String()
}

func quote(s string) string { return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"` }

// invisible lists printable-category runes that render blank or as line breaks.
var invisible = map[rune]bool{
	0x115F: true, 0x1160: true, 0x17B4: true, 0x17B5: true, 0x180E: true,
	0x2800: true, 0x3164: true, 0xFFA0: true,
}

// clean keeps printable runes only (dropping control, format, separator and
// blank-rendering characters) and truncates to maxLineRunes. cut reports
// whether it truncated.
func clean(s string) (out string, cut bool) {
	rs := make([]rune, 0, len(s))
	for _, c := range s {
		if (unicode.IsPrint(c) || c == ' ') && !invisible[c] {
			rs = append(rs, c)
		}
	}
	if len(rs) > maxLineRunes {
		rs, cut = append(rs[:maxLineRunes], '…'), true
	}
	return string(rs), cut
}
