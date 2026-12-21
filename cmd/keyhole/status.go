package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/keyhole-mcp/keyhole/internal/control"
)

func newStatusCmd() *cobra.Command {
	var (
		flush, asJSON bool
	)
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show daemon state",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := client()
			if err != nil {
				return err
			}
			if flush {
				if err := c.FlushSecrets(); err != nil {
					return err
				}
			}
			st, err := c.Status()
			if err != nil {
				return err
			}
			if asJSON {
				return printJSON(cmd, st)
			}
			printStatus(cmd, st)
			return nil
		},
	}
	cmd.Flags().BoolVar(&flush, "flush-secrets", false, "drop cached secrets first")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print raw JSON")
	return cmd
}

func printJSON(cmd *cobra.Command, v any) error {
	enc := json.NewEncoder(cmd.OutOrStdout())
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func printStatus(cmd *cobra.Command, st control.StatusResponse) {
	w := cmd.OutOrStdout()
	fmt.Fprintf(w, "providers: %s\n", strings.Join(st.Providers, ", "))
	fmt.Fprintf(w, "profiles: %d\n", len(st.Profiles))
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	for _, p := range st.Profiles {
		fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\n", p.ID, p.Harness, strings.Join(p.Servers, ","), p.ProjectDir)
	}
	_ = tw.Flush()
	fmt.Fprintf(w, "backends: %d\n", len(st.Backends))
	for _, b := range st.Backends {
		state := "stopped"
		if b.Running {
			state = "running"
		}
		fmt.Fprintf(tw, "  %s/%s\t%s\n", b.Key.Profile, b.Key.Server, state)
	}
	_ = tw.Flush()
	fmt.Fprintf(w, "pending approvals: %d\n", len(st.Pending))
}
