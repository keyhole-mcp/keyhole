package main

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/keyhole-mcp/keyhole/internal/control"
	"github.com/keyhole-mcp/keyhole/internal/harness"
	"github.com/keyhole-mcp/keyhole/internal/profile"
)

func newRemoveCmd() *cobra.Command {
	var (
		cf  clientFlags
		out string
	)
	cmd := &cobra.Command{
		Use:   "remove",
		Short: "Remove the project's profile and its entries from the harness config",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			project, err := cf.projectDir()
			if err != nil {
				return err
			}
			id, err := profile.ID(project)
			if err != nil {
				return err
			}
			c, err := client()
			if err != nil {
				return err
			}
			list, err := c.List()
			if err != nil {
				return err
			}
			var found *control.ProfileStatus
			for i := range list {
				if list[i].ID == id {
					found = &list[i]
				}
			}
			if found == nil {
				return fmt.Errorf("no keyhole profile for %s (run keyhole apply first)", project)
			}
			if len(found.Managed) > 0 {
				em, err := harness.Get(found.Harness)
				if err != nil {
					return err
				}
				path := out
				if path == "" {
					path = em.DefaultPath(project)
				}
				if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
					fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s not found; remove these entries by hand if they exist elsewhere (or use --out): %s\n",
						path, strings.Join(found.Managed, ", "))
				} else if err != nil {
					return err
				} else if _, err := em.Write(path, nil, found.Managed, false); err != nil {
					return err
				}
			}
			if err := c.Remove(id); err != nil {
				return err
			}
			if !cf.quiet {
				fmt.Fprintf(cmd.OutOrStdout(), "removed %s\n", id)
			}
			return nil
		},
	}
	cf.add(cmd, true)
	cmd.Flags().StringVar(&out, "out", "", "harness config file to clean (default: the harness's project file)")
	return cmd
}
