package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/keyhole-mcp/keyhole/internal/service"
)

// Test seams.
var (
	serviceInstall    = service.Install
	serviceUninstall  = service.Uninstall
	serviceStatus     = service.Status
	serviceExecutable = func() (string, error) {
		exe, err := os.Executable()
		if err != nil {
			return "", err
		}
		return filepath.EvalSymlinks(exe)
	}
)

// suspectExecutable reports whether path looks like a throwaway binary (go
// run or a temp dir) that must not be installed as a service.
func suspectExecutable(path string) bool {
	if strings.Contains(path, "go-build") {
		return true
	}
	tmp := os.TempDir()
	if r, err := filepath.EvalSymlinks(tmp); err == nil {
		tmp = r
	}
	for _, t := range []string{os.TempDir(), tmp} {
		if strings.HasPrefix(path, filepath.Clean(t)+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

func newServiceCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "service",
		Short: "Install the daemon as a systemd user service or launchd agent",
	}
	var quiet bool
	install := &cobra.Command{
		Use:   "install",
		Short: "Install and start the service for this keyhole binary",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			exe, err := serviceExecutable()
			if err != nil {
				return fmt.Errorf("locate executable: %w", err)
			}
			if suspectExecutable(exe) {
				fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s looks temporary (go run or a temp directory); install a built keyhole binary instead\n", exe)
			}
			if err := serviceInstall(exe, service.Options{Hint: cmd.ErrOrStderr()}); err != nil {
				return err
			}
			if !quiet {
				fmt.Fprintf(cmd.OutOrStdout(), "service installed for %s\n", exe)
			}
			return nil
		},
	}
	uninstall := &cobra.Command{
		Use:   "uninstall",
		Short: "Stop and remove the service",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := serviceUninstall(service.Options{Hint: cmd.ErrOrStderr()}); err != nil {
				return err
			}
			if !quiet {
				fmt.Fprintln(cmd.OutOrStdout(), "service removed")
			}
			return nil
		},
	}
	status := &cobra.Command{
		Use:   "status",
		Short: "Show the service state",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := serviceStatus(service.Options{})
			if err != nil {
				return err
			}
			fmt.Fprint(cmd.OutOrStdout(), s)
			return nil
		},
	}
	for _, c := range []*cobra.Command{install, uninstall} {
		c.Flags().BoolVarP(&quiet, "quiet", "q", false, "print only errors")
	}
	cmd.AddCommand(install, uninstall, status)
	return cmd
}
