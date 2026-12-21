package main

import (
	"fmt"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/keyhole-mcp/keyhole/internal/profile"
)

func newApprovalsCmd() *cobra.Command {
	root := &cobra.Command{Use: "approvals", Short: "List or revoke remembered approvals"}

	var asJSON bool
	list := &cobra.Command{
		Use:   "list",
		Short: "List remembered approvals and pending requests",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := client()
			if err != nil {
				return err
			}
			r, err := c.Approvals()
			if err != nil {
				return err
			}
			if asJSON {
				return printJSON(cmd, r)
			}
			tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "PROFILE\tSERVER\tAPPROVED")
			for _, e := range r.Approved {
				fmt.Fprintf(tw, "%s\t%s\t%s\n", e.Profile, e.Server, e.ApprovedAt.Format(time.RFC3339))
			}
			if len(r.Pending) > 0 {
				fmt.Fprintln(tw, "\nPENDING ID\tPROFILE\tSERVER")
				for _, p := range r.Pending {
					fmt.Fprintf(tw, "%s\t%s\t%s\n", p.ID, p.Request.Profile, p.Request.Server)
				}
			}
			return tw.Flush()
		},
	}
	list.Flags().BoolVar(&asJSON, "json", false, "print raw JSON")

	var cf clientFlags
	revoke := &cobra.Command{
		Use:   "revoke <server>",
		Short: "Forget the approval of a server of the project",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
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
			return c.Revoke(id, args[0])
		},
	}
	cf.add(revoke, false)
	root.AddCommand(list, revoke)
	return root
}

func newApproveCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "approve <pending-id>",
		Short: "Approve a pending request (headless approval mode)",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			c, err := client()
			if err != nil {
				return err
			}
			return c.Approve(args[0])
		},
	}
}

func newDenyCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "deny <pending-id>",
		Short: "Deny a pending request (headless approval mode)",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			c, err := client()
			if err != nil {
				return err
			}
			return c.Deny(args[0])
		},
	}
}
