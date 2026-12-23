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
	"github.com/keyhole-mcp/keyhole/internal/spec"
)

func newApplyCmd() *cobra.Command {
	var (
		cf        clientFlags
		harnesses []string
		in, out   string
		force     bool
	)
	cmd := &cobra.Command{
		Use:   "apply",
		Short: "Register the project's keyhole.json with the daemon and write the harness configs",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runApply(cmd, cf, harnesses, in, out, force)
		},
	}
	cf.add(cmd, true)
	cmd.Flags().StringSliceVar(&harnesses, "harness", []string{harnessAuto}, "harnesses to write, repeated or comma-separated: claude-code, codex, cursor, or auto (those applied before and those found in the project, else claude-code)")
	cmd.Flags().StringVar(&in, "in", "", "spec file (default: <project>/keyhole.json; if that is missing, the project has no servers besides keyhole)")
	cmd.Flags().StringVar(&out, "out", "", "harness config file to write (default: the harness's project file); needs a single harness")
	cmd.Flags().BoolVar(&force, "force", false, "overwrite entries not managed by keyhole")
	return cmd
}

func runApply(cmd *cobra.Command, cf clientFlags, harnesses []string, in, out string, force bool) error {
	project, err := cf.projectDir()
	if err != nil {
		return err
	}
	if err := checkHarnessNames(harnesses); err != nil {
		return err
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
	ems, note, err := chooseHarnesses(c, project, harnesses)
	if err != nil {
		return err
	}
	if out != "" && len(ems) > 1 {
		return fmt.Errorf("--out writes one file, but there are %d harnesses (%s): choose one with --harness", len(ems), emitterNames(ems))
	}
	if note != "" && !cf.quiet {
		fmt.Fprintln(cmd.ErrOrStderr(), note)
	}
	resp, err := c.Apply(cmd.Context(), control.ApplyRequest{ProjectDir: project, Spec: f})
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
	files := make([]harnessFile, 0, len(ems))
	for _, em := range ems {
		path := out
		if path == "" {
			path = em.DefaultPath(project)
		}
		// Ignore the file before it exists, so the token never sits in an
		// un-ignored file.
		if err := ensureIgnored(cmd, project, path, cf.quiet); err != nil {
			return fmt.Errorf("make git ignore %s: %w (nothing written)", path, err)
		}
		files = append(files, harnessFile{em: em, path: path, managed: resp.Harnesses[em.Name()]})
	}
	managed, undo, err := writeHarnessFiles(files, entries, force)
	if err != nil {
		return err
	}
	// Harnesses not written now keep their names.
	for n, names := range resp.Harnesses {
		if _, ok := managed[n]; !ok {
			managed[n] = names
		}
	}
	if err := setHarnesses(c, resp.Profile, managed); err != nil {
		undo()
		return fmt.Errorf("record managed entries with the daemon: %w (the harness files were restored; if keyhole was just upgraded, restart the daemon, then rerun keyhole apply)", err)
	}
	for _, em := range ems {
		if w, ok := em.(harness.Warner); ok {
			for _, msg := range w.Warnings() {
				fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s\n", msg)
			}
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

func emitterNames(ems []harness.Emitter) string {
	names := make([]string, len(ems))
	for i, em := range ems {
		names[i] = em.Name()
	}
	return strings.Join(names, ", ")
}

// setHarnesses records the emitted names by harness; tests replace it.
var setHarnesses = func(c *control.Client, id string, managed map[string][]string) error {
	return c.SetHarnesses(id, managed)
}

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
