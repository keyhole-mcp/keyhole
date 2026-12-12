package main

import (
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/mahe-fi/keyhole/internal/config"
	"github.com/mahe-fi/keyhole/internal/daemon"
)

// applyTesting is set only by integration builds (testing_integration.go); it
// replaces the approver and providers according to the [testing] config.
var applyTesting func(cfg config.Config, o *daemon.Overrides, log *slog.Logger)

func newDaemonCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "daemon",
		Short: "Run the keyhole daemon in the foreground",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			path, err := configPath(cmd)
			if err != nil {
				return err
			}
			cfg, err := config.Load(path)
			if err != nil {
				return err
			}
			dirs, err := defaultDirs()
			if err != nil {
				return err
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			log := slog.New(slog.NewJSONHandler(cmd.ErrOrStderr(), nil))
			o := daemon.Overrides{Logger: log}
			if applyTesting != nil && cfg.Testing != nil {
				applyTesting(cfg, &o, log)
			}
			return daemon.Run(ctx, cfg, dirs, o)
		},
	}
}
