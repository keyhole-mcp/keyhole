// Package approval gates secret resolution behind a human decision. Approvals
// live in memory only.
package approval

import (
	"fmt"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/mahe-fi/keyhole/internal/spec"
)

const (
	maxLineRunes = 200
	maxListLines = 20
)

// Request describes what the user is asked to approve. Refs holds display
// forms only, never secret values.
type Request struct {
	Profile    string
	ProjectDir string
	Server     string
	Command    string
	Args       []string
	Cwd        string
	Executable string // resolved absolute path, "" for http servers
	ExecSHA256 string // hex sha256 of Executable, "" for http servers
	Refs       []string
	Unpinnable bool
}

// NewRequest builds the approval request for a server spec, resolving and
// hashing the executable for stdio servers.
func NewRequest(profile, projectDir, name string, s spec.Server) (Request, error) {
	kind, err := s.Kind()
	if err != nil {
		return Request{}, err
	}
	r := Request{Profile: profile, ProjectDir: projectDir, Server: name}
	for _, ref := range s.Refs() {
		r.Refs = append(r.Refs, ref.String())
	}
	if kind != "stdio" {
		return r, nil
	}
	r.Command = s.Command
	r.Args = append([]string(nil), s.Args...)
	r.Cwd = s.Cwd
	switch {
	case r.Cwd == "":
		r.Cwd = projectDir
	case !filepath.IsAbs(r.Cwd):
		r.Cwd = filepath.Join(projectDir, r.Cwd)
	}
	exe, err := resolveExecutable(s.Command, r.Cwd)
	if err != nil {
		return Request{}, fmt.Errorf("server %q: %w", name, err)
	}
	sum, err := hashFile(exe)
	if err != nil {
		return Request{}, fmt.Errorf("server %q: %w", name, err)
	}
	r.Executable, r.ExecSHA256 = exe, sum
	r.Unpinnable = isUnpinnable(s.Command) || isUnpinnable(exe)
	return r, nil
}

// DialogText renders the prompt shown to the user. All dynamic parts are
// stripped of control characters and truncated so they cannot spoof or hide
// the warning.
func (r Request) DialogText() string {
	var b strings.Builder
	fmt.Fprintf(&b, "keyhole: allow project %q to run server %q with secrets?", clean(r.ProjectDir), clean(r.Server))
	if r.Command != "" {
		b.WriteString("\ncommand: " + clean(r.Command))
		if len(r.Args) > 0 {
			b.WriteString("\nargs:")
			b.WriteString(listLines(r.Args))
		}
		b.WriteString("\ncwd: " + clean(r.Cwd))
		sum := r.ExecSHA256
		if len(sum) > 12 {
			sum = sum[:12]
		}
		b.WriteString("\nexecutable: " + clean(r.Executable) + " (sha256 " + clean(sum) + ")")
	}
	if len(r.Refs) > 0 {
		b.WriteString("\nsecrets:")
		b.WriteString(listLines(r.Refs))
	}
	if r.Unpinnable {
		b.WriteString("\nWARNING: " + clean(r.Command) + " runs code that keyhole cannot pin.")
	}
	return b.String()
}

func listLines(items []string) string {
	var b strings.Builder
	for i, it := range items {
		if i == maxListLines {
			fmt.Fprintf(&b, "\n  … (+%d more)", len(items)-maxListLines)
			break
		}
		b.WriteString("\n  " + clean(it))
	}
	return b.String()
}

// clean removes control and format characters (newlines, escapes, bidi
// overrides) and truncates to maxLineRunes.
func clean(s string) string {
	out := make([]rune, 0, len(s))
	for _, c := range s {
		if unicode.IsControl(c) || unicode.Is(unicode.Cf, c) {
			continue
		}
		out = append(out, c)
	}
	if len(out) > maxLineRunes {
		out = append(out[:maxLineRunes], '…')
	}
	return string(out)
}
