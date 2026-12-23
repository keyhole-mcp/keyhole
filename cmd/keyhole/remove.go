package main

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/keyhole-mcp/keyhole/internal/harness"
)

func newRemoveCmd() *cobra.Command {
	var (
		cf  clientFlags
		out string
	)
	cmd := &cobra.Command{
		Use:   "remove",
		Short: "Remove the project's profile and its entries from the harness configs",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			project, err := cf.projectDir()
			if err != nil {
				return err
			}
			c, err := client()
			if err != nil {
				return err
			}
			found, err := findProfile(c, project)
			if err != nil {
				return err
			}
			if found == nil {
				return fmt.Errorf("no keyhole profile for %s (run keyhole apply first)", project)
			}
			if out != "" && len(found.Harnesses) > 1 {
				return fmt.Errorf("--out cleans one file, but keyhole wrote files for %s: run keyhole remove without --out, then delete the entries in %s by hand",
					strings.Join(slices.Sorted(maps.Keys(found.Harnesses)), ", "), out)
			}
			var files []harnessFile
			for _, name := range slices.Sorted(maps.Keys(found.Harnesses)) {
				managed := found.Harnesses[name]
				if len(managed) == 0 {
					continue
				}
				em, err := harness.Get(name)
				if err != nil {
					return err
				}
				path := out
				if path == "" {
					path = em.DefaultPath(project)
				}
				if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
					fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s not found; remove these entries by hand if they exist elsewhere (or use --out): %s\n",
						path, strings.Join(managed, ", "))
					continue
				} else if err != nil {
					return err
				}
				files = append(files, harnessFile{em: em, path: path, managed: managed})
			}
			if _, _, err := writeHarnessFiles(files, nil, false); err != nil {
				return err
			}
			if err := c.Remove(found.ID); err != nil {
				return err
			}
			if !cf.quiet {
				fmt.Fprintf(cmd.OutOrStdout(), "removed %s\n", found.ID)
			}
			return nil
		},
	}
	cf.add(cmd, true)
	cmd.Flags().StringVar(&out, "out", "", "harness config file to clean (default: the harness's project file)")
	return cmd
}
