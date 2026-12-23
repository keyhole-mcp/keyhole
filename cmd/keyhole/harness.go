package main

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/keyhole-mcp/keyhole/internal/control"
	"github.com/keyhole-mcp/keyhole/internal/harness"
	"github.com/keyhole-mcp/keyhole/internal/profile"
)

const (
	harnessAuto    = "auto"        // --harness value: see chooseHarnesses
	harnessDefault = "claude-code" // auto, when nothing in the project tells
)

// checkHarnessNames rejects --harness values that name no harness.
func checkHarnessNames(names []string) error {
	if len(names) == 0 {
		return errors.New("--harness needs a value")
	}
	for _, n := range names {
		if n == harnessAuto {
			continue
		}
		if _, err := harness.Get(n); err != nil {
			return err
		}
	}
	return nil
}

// findProfile returns the stored profile of project, or nil. It fails when
// the daemon does not report harnesses: one still running from before an
// upgrade would lose the names keyhole manages.
func findProfile(c *control.Client, project string) (*control.ProfileStatus, error) {
	id, err := profile.ID(project)
	if err != nil {
		return nil, err
	}
	list, err := c.List()
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].ID == id {
			if list[i].Harnesses == nil {
				return nil, errors.New("the running keyhole daemon is older than this command: restart it (keyhole service install, or rerun keyhole daemon), then try again")
			}
			return &list[i], nil
		}
	}
	return nil, nil
}

// chooseHarnesses expands the --harness values to emitters, without
// duplicates and sorted by name. auto stands for every harness applied to
// the project before and every one found in it, or the default if there is
// none; note then says what it chose and why.
func chooseHarnesses(c *control.Client, project string, names []string) (ems []harness.Emitter, note string, err error) {
	p, err := findProfile(c, project) // also when unused below: it refuses an old daemon
	if err != nil {
		return nil, "", err
	}
	why := map[string]string{} // harness name -> reason, "" when named
	if slices.Contains(names, harnessAuto) {
		for _, em := range harness.Detect(project) {
			why[em.Name()] = "found in the project"
		}
		if p != nil {
			for n := range p.Harnesses {
				why[n] = "applied before"
			}
		}
		if len(why) == 0 {
			why[harnessDefault] = "default, none found"
		}
		var parts []string
		for _, n := range slices.Sorted(maps.Keys(why)) {
			parts = append(parts, fmt.Sprintf("%s (%s)", n, why[n]))
		}
		note = "harness: " + strings.Join(parts, ", ") + "; choose with --harness"
	}
	for _, n := range names {
		if n != harnessAuto {
			why[n] = ""
		}
	}
	for _, n := range slices.Sorted(maps.Keys(why)) {
		em, err := harness.Get(n)
		if err != nil {
			return nil, "", err
		}
		ems = append(ems, em)
	}
	return ems, note, nil
}

// harnessFile is one harness config file to write.
type harnessFile struct {
	em      harness.Emitter
	path    string
	managed []string // names keyhole wrote into it before
}

// writeHarnessFiles merges entries into every file, or changes none: an
// error undoes the files already written. It returns the names now managed,
// by harness, and undo, which restores all files.
func writeHarnessFiles(files []harnessFile, entries []harness.Entry, force bool) (managed map[string][]string, undo func(), err error) {
	var undos []func()
	undo = func() {
		for _, f := range slices.Backward(undos) {
			f()
		}
	}
	managed = map[string][]string{}
	for _, f := range files {
		restore, err := snapshot(f.path)
		if err != nil {
			undo()
			return nil, nil, err
		}
		names, err := f.em.Write(f.path, entries, f.managed, force)
		undos = append(undos, restore)
		if err != nil {
			undo()
			return nil, nil, err
		}
		managed[f.em.Name()] = names
	}
	return managed, undo, nil
}

// snapshot returns a function that puts the file at path back as it is now.
// If the file is missing, that removes it again, and its directory if that
// is missing now too: a leftover .cursor/ would count as a detected harness.
func snapshot(path string) (restore func(), err error) {
	data, err := os.ReadFile(path)
	switch {
	case err == nil:
		return func() { _ = harness.WriteFileAtomic(path, data) }, nil
	case !errors.Is(err, os.ErrNotExist):
		return nil, err
	}
	dir := filepath.Dir(path)
	_, statErr := os.Stat(dir)
	return func() {
		_ = os.Remove(path)
		if errors.Is(statErr, os.ErrNotExist) {
			_ = os.Remove(dir) // only succeeds when empty
		}
	}, nil
}
