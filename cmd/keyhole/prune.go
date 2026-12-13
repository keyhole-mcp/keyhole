package main

import (
	"fmt"

	"github.com/spf13/cobra"
)

func newPruneCmd() *cobra.Command {
	var cf clientFlags
	cmd := &cobra.Command{
		Use:   "prune",
		Short: "Remove stale profiles",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := client()
			if err != nil {
				return err
			}
			removed, err := c.Prune()
			if err != nil {
				return err
			}
			if !cf.quiet {
				for _, id := range removed {
					fmt.Fprintln(cmd.OutOrStdout(), id)
				}
			}
			return nil
		},
	}
	cmd.Flags().BoolVarP(&cf.quiet, "quiet", "q", false, "print only errors")
	return cmd
}
