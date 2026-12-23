package main

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/keyhole-mcp/keyhole/internal/control"
)

func newStatusCmd() *cobra.Command {
	var (
		flush, asJSON, ack bool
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
				if err := printJSON(cmd, st); err != nil {
					return err
				}
			} else {
				printStatus(cmd, st, ack)
			}
			// Acknowledge only what was printed: an event that arrived
			// since has a higher ID and stays listed.
			if ack && len(st.Events) > 0 {
				return c.AckEvents(st.Events[len(st.Events)-1].ID)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&flush, "flush-secrets", false, "drop cached secrets first")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print raw JSON")
	cmd.Flags().BoolVar(&ack, "ack", false, "acknowledge the security events shown")
	return cmd
}

func printJSON(cmd *cobra.Command, v any) error {
	enc := json.NewEncoder(cmd.OutOrStdout())
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func printStatus(cmd *cobra.Command, st control.StatusResponse, ack bool) {
	w := cmd.OutOrStdout()
	printEvents(w, st, ack)
	fmt.Fprintf(w, "providers: %s\n", strings.Join(st.Providers, ", "))
	fmt.Fprintf(w, "profiles: %d\n", len(st.Profiles))
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	for _, p := range st.Profiles {
		fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\n", p.ID, strings.Join(slices.Sorted(maps.Keys(p.Harnesses)), ","), strings.Join(p.Servers, ","), p.ProjectDir)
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

// printEvents prints the unacknowledged security events, newest last,
// before everything else so they are noticed.
func printEvents(w io.Writer, st control.StatusResponse, ack bool) {
	if len(st.Events) == 0 && st.EventsDropped == 0 {
		return
	}
	fmt.Fprintf(w, "security events: %d\n", len(st.Events))
	for _, e := range st.Events {
		line := "  " + e.Last.Local().Format("2006-01-02 15:04") + "  " + e.Summary
		if e.Count > 1 {
			line += fmt.Sprintf(" (×%d)", e.Count)
		}
		switch {
		case e.Project != "" && e.Server != "":
			line += "  " + e.Project + " / " + e.Server
		case e.Server != "":
			line += "  " + e.Server
		}
		fmt.Fprintln(w, line)
		fmt.Fprintln(w, "    "+e.Body)
	}
	if st.EventsDropped > 0 {
		fmt.Fprintf(w, "  (%d older events dropped)\n", st.EventsDropped)
	}
	if !ack {
		fmt.Fprintln(w, "  run keyhole status --ack to clear")
	}
}
