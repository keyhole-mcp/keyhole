package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/keyhole-mcp/keyhole/internal/control"
	"github.com/keyhole-mcp/keyhole/internal/paths"
	"github.com/keyhole-mcp/keyhole/internal/version"

	// Register the harness emitters.
	_ "github.com/keyhole-mcp/keyhole/internal/harness/claudecode"
	_ "github.com/keyhole-mcp/keyhole/internal/harness/codex"
	_ "github.com/keyhole-mcp/keyhole/internal/harness/cursor"
)

// defaultDirs resolves the platform directories; tests replace it.
var defaultDirs = paths.Default

// exitError carries a process exit code. An empty message prints nothing.
type exitError struct {
	code int
	err  error
}

func (e *exitError) Error() string {
	if e.err == nil {
		return ""
	}
	return e.err.Error()
}

func (e *exitError) Unwrap() error { return e.err }

// exitCode maps an error to the process exit code: 0 for nil, the carried
// code for an exitError, otherwise 1.
func exitCode(err error) int {
	if err == nil {
		return 0
	}
	var ee *exitError
	if errors.As(err, &ee) {
		return ee.code
	}
	return 1
}

// newRootCmd builds the root command and its subcommands.
func newRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:           "keyhole",
		Short:         "MCP proxy daemon that injects secrets from password managers",
		Version:       version.Version,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.SetVersionTemplate("keyhole {{.Version}}\n")
	root.PersistentFlags().String("config", "", "daemon config file (default: platform config directory)")
	root.AddCommand(
		newDaemonCmd(), newApplyCmd(), newRemoveCmd(), newStatusCmd(), newPruneCmd(),
		newApprovalsCmd(), newApproveCmd(), newDenyCmd(), newSecretCmd(), newServiceCmd(),
	)
	return root
}

// client returns a control client for the platform socket.
func client() (*control.Client, error) {
	d, err := defaultDirs()
	if err != nil {
		return nil, err
	}
	return control.NewClient(d.SocketPath()), nil
}

// configPath returns the --config value or the platform default.
func configPath(cmd *cobra.Command) (string, error) {
	if p, _ := cmd.Flags().GetString("config"); p != "" {
		return p, nil
	}
	d, err := defaultDirs()
	if err != nil {
		return "", err
	}
	return d.ConfigFile(), nil
}

// clientFlags are the flags shared by commands that act on a project.
type clientFlags struct {
	project string
	quiet   bool
}

func (f *clientFlags) add(cmd *cobra.Command, withQuiet bool) {
	cmd.Flags().StringVar(&f.project, "project", "", "project directory (default: current directory)")
	if withQuiet {
		cmd.Flags().BoolVarP(&f.quiet, "quiet", "q", false, "print only errors")
	}
}

// projectDir returns the absolute project directory.
func (f *clientFlags) projectDir() (string, error) {
	dir := f.project
	if dir == "" {
		var err error
		if dir, err = os.Getwd(); err != nil {
			return "", err
		}
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("project directory: %w", err)
	}
	return abs, nil
}
