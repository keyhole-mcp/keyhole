package main

import (
	"github.com/spf13/cobra"

	"github.com/mahe-fi/keyhole/internal/version"
)

// newRootCmd builds the root command. Subcommands are added with
// root.AddCommand in their own files under cmd/keyhole.
func newRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:           "keyhole",
		Short:         "MCP proxy daemon that injects secrets from password managers",
		Version:       version.Version,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.SetVersionTemplate("keyhole {{.Version}}\n")
	return root
}
