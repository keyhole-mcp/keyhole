package main

import (
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/keyhole-mcp/keyhole/internal/config"
	"github.com/keyhole-mcp/keyhole/internal/daemon"
	"github.com/keyhole-mcp/keyhole/internal/harden"
)

// applyTesting is set only by integration builds (testing_integration.go); it
// replaces the approver and providers according to the [testing] config.
var applyTesting func(cfg config.Config, o *daemon.Overrides, log *slog.Logger)

// hardenProcess and loadDaemonConfig are seams for the test that checks the
// daemon hardens itself before it loads config or resolves anything.
var (
	hardenProcess    = harden.Process
	loadDaemonConfig = config.Load
)

// installDaemonLogger makes a JSON logger at level the process default, so
// every package that logs through slog's default logger emits JSON too.
func installDaemonLogger(w io.Writer, level slog.Level) *slog.Logger {
	log := slog.New(slog.NewJSONHandler(w, &slog.HandlerOptions{Level: level}))
	slog.SetDefault(log)
	return log
}

func newDaemonCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "daemon",
		Short: "Run the keyhole daemon in the foreground",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := hardenProcess(); err != nil {
				return fmt.Errorf("harden daemon process: %w", err)
			}
			path, err := configPath(cmd)
			if err != nil {
				return err
			}
			cfg, err := loadDaemonConfig(path)
			if err != nil {
				return err
			}
			dirs, err := defaultDirs()
			if err != nil {
				return err
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			log := installDaemonLogger(cmd.ErrOrStderr(), cfg.SlogLevel())
			o := daemon.Overrides{Logger: log}
			if applyTesting != nil && cfg.Testing != nil {
				applyTesting(cfg, &o, log)
			}
			return daemon.Run(ctx, cfg, dirs, o)
		},
	}
}
