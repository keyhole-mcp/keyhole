package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/keyhole-mcp/keyhole/internal/control"
	"github.com/keyhole-mcp/keyhole/internal/harness"
	"github.com/keyhole-mcp/keyhole/internal/profile"
	"github.com/keyhole-mcp/keyhole/internal/spec"
)

const (
	harnessAuto     = "auto"        // --harness value: let autoHarness choose
	harnessFallback = "claude-code" // when nothing in the project tells
)

func newApplyCmd() *cobra.Command {
	var (
		cf      clientFlags
		hname   string
		in, out string
		force   bool
	)
	cmd := &cobra.Command{
		Use:   "apply",
		Short: "Register the project's keyhole.json with the daemon and write the harness config",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runApply(cmd, cf, hname, in, out, force)
		},
	}
	cf.add(cmd, true)
	cmd.Flags().StringVar(&hname, "harness", harnessAuto, "harness to write: claude-code, codex, cursor, or auto (the one of the last apply, else the one found in the project, else claude-code)")
	cmd.Flags().StringVar(&in, "in", "", "spec file (default: <project>/keyhole.json; if that is missing, the project has no servers besides keyhole)")
	cmd.Flags().StringVar(&out, "out", "", "harness config file to write (default: the harness's project file)")
	cmd.Flags().BoolVar(&force, "force", false, "overwrite entries not managed by keyhole")
	return cmd
}

func runApply(cmd *cobra.Command, cf clientFlags, hname, in, out string, force bool) error {
	project, err := cf.projectDir()
	if err != nil {
		return err
	}
	var em harness.Emitter
	if hname != harnessAuto {
		if em, err = harness.Get(hname); err != nil {
			return err
		}
	}
	defaulted := in == ""
	if defaulted {
		in = filepath.Join(project, "keyhole.json")
	}
	var f spec.File
	// Without keyhole.json the project has no servers of its own yet: apply
	// still emits the built-in keyhole server, which helps write the file.
	switch data, err := os.ReadFile(in); {
	case defaulted && errors.Is(err, os.ErrNotExist):
		// Also with -q: a missing file removes every server applied before.
		fmt.Fprintf(cmd.ErrOrStderr(), "no keyhole.json in %s: applying only the built-in keyhole server (any servers applied before are removed)\n", project)
	case err != nil:
		return fmt.Errorf("read spec: %w", err)
	default:
		if f, err = spec.Parse(data); err != nil {
			return err
		}
	}
	if err := f.Validate(); err != nil {
		return fmt.Errorf("invalid %s: %w", filepath.Base(in), err)
	}
	c, err := client()
	if err != nil {
		return err
	}
	if em == nil {
		var why string
		if em, why, err = autoHarness(c, project); err != nil {
			return err
		}
		if !cf.quiet {
			fmt.Fprintf(cmd.ErrOrStderr(), "harness: %s (%s; choose with --harness)\n", em.Name(), why)
		}
	}
	resp, err := c.Apply(cmd.Context(), control.ApplyRequest{ProjectDir: project, Harness: em.Name(), Spec: f})
	if err != nil {
		return err
	}

	names := make([]string, 0, len(resp.Servers))
	for n := range resp.Servers {
		names = append(names, n)
	}
	sort.Strings(names)
	var entries []harness.Entry
	for _, n := range names {
		if st := resp.Servers[n]; st.URL != "" {
			entries = append(entries, harness.Entry{Name: n, URL: st.URL, Headers: st.Headers})
		}
	}
	path := out
	if path == "" {
		path = em.DefaultPath(project)
	}
	// Ignore the file before it exists, so the token never sits in an
	// un-ignored file.
	if err := ensureIgnored(cmd, project, path, cf.quiet); err != nil {
		return fmt.Errorf("make git ignore %s: %w (nothing written)", path, err)
	}
	prevData, prevErr := os.ReadFile(path)
	managed, err := em.Write(path, entries, resp.Managed, force)
	if err != nil {
		return err
	}
	if err := setManaged(c, resp.Profile, managed); err != nil {
		if prevErr == nil {
			_ = harness.WriteFileAtomic(path, prevData)
		} else if errors.Is(prevErr, os.ErrNotExist) {
			_ = os.Remove(path)
		}
		return fmt.Errorf("record managed entries with the daemon: %w (the harness file was restored; rerun keyhole apply)", err)
	}
	if w, ok := em.(harness.Warner); ok {
		for _, msg := range w.Warnings() {
			fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s\n", msg)
		}
	}

	notReady := false
	for _, n := range names {
		st := resp.Servers[n]
		var line string
		switch st.Status {
		case control.StatusReady:
			line = fmt.Sprintf("✓ %s  %s", n, st.URL)
		case control.StatusDenied:
			notReady = true
			line = fmt.Sprintf("✗ %s  denied", n)
		default:
			notReady = true
			line = fmt.Sprintf("✗ %s  error: %s", n, st.Error)
		}
		if !cf.quiet {
			fmt.Fprintln(cmd.OutOrStdout(), line)
		}
	}
	if notReady {
		return &exitError{code: 2}
	}
	return nil
}

// autoHarness chooses the harness for project and says why. The harness of
// the last apply wins over detection: the profile's managed names belong to
// that harness's file, and a directory that appears later (a teammate commits
// .cursor/) must not move the project.
func autoHarness(c *control.Client, project string) (em harness.Emitter, why string, err error) {
	id, err := profile.ID(project)
	if err != nil {
		return nil, "", err
	}
	list, err := c.List()
	if err != nil {
		return nil, "", err
	}
	for _, p := range list {
		if p.ID != id {
			continue
		}
		if em, err := harness.Get(p.Harness); err == nil {
			return em, "used by the last apply", nil
		}
	}
	found := harness.Detect(project)
	switch len(found) {
	case 0:
		em, err := harness.Get(harnessFallback)
		return em, "none found in the project", err
	case 1:
		return found[0], "found in the project", nil
	}
	names := make([]string, len(found))
	for i, e := range found {
		names[i] = e.Name()
	}
	return nil, "", fmt.Errorf("the project is set up for several harnesses (%s): choose one with --harness; later applies keep it", strings.Join(names, ", "))
}

// setManaged records the emitted names; tests replace it.
var setManaged = func(c *control.Client, id string, names []string) error { return c.SetManaged(id, names) }

// ensureIgnored adds the generated file to the project's .gitignore, or,
// for a file outside the project, to the info/exclude of the git repository
// it is in. Problems that concern the token leaking into git are warnings.
func ensureIgnored(cmd *cobra.Command, project, path string, quiet bool) error {
	warn := func(format string, a ...any) {
		fmt.Fprintf(cmd.ErrOrStderr(), "warning: "+format+"\n", a...)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(project, abs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		ex, changed, err := harness.EnsureExcluded(abs)
		switch {
		case errors.Is(err, harness.ErrTracked):
			warn("%v", err)
		case err != nil:
			warn("could not make git ignore %s (it contains an endpoint token): %v", path, err)
		case ex.Root == "":
			warn("%s is outside the project and not in a git repository; it contains an endpoint token, so keep it out of shared folders", path)
		case changed && !quiet:
			fmt.Fprintf(cmd.ErrOrStderr(), "%s is outside the project; added it to %s (local to that clone, never committed)\n", path, ex.ExcludeFile)
		}
		return nil
	}
	if _, err := harness.EnsureGitignored(project, filepath.ToSlash(rel)); err != nil {
		if errors.Is(err, harness.ErrTracked) {
			warn("%v", err)
			return nil
		}
		return err
	}
	return nil
}
