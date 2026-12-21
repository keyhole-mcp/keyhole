package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/keyhole-mcp/keyhole/internal/config"
)

func TestDaemonLoggerIsDefaultJSONWithLevel(t *testing.T) {
	prev := slog.Default()
	t.Cleanup(func() { slog.SetDefault(prev) })

	var buf bytes.Buffer
	installDaemonLogger(&buf, slog.LevelWarn)
	// Packages that log through the default logger, as internal/* do.
	slog.Info("dropped below level")
	slog.With("server", "x").Warn("kept", "k", "v")

	out := strings.TrimSpace(buf.String())
	if strings.Contains(out, "dropped below level") {
		t.Fatalf("info line not filtered at warn: %s", out)
	}
	var rec map[string]any
	if err := json.Unmarshal([]byte(out), &rec); err != nil {
		t.Fatalf("default logger output is not JSON: %q: %v", out, err)
	}
	if rec["msg"] != "kept" || rec["server"] != "x" || rec["level"] != "WARN" {
		t.Fatalf("record %v", rec)
	}
}

// stubDaemonSeams replaces hardenProcess and loadDaemonConfig with recorders.
func stubDaemonSeams(t *testing.T, hardenErr error) *[]string {
	t.Helper()
	var calls []string
	prevH, prevL := hardenProcess, loadDaemonConfig
	t.Cleanup(func() { hardenProcess, loadDaemonConfig = prevH, prevL })
	hardenProcess = func() error { calls = append(calls, "harden"); return hardenErr }
	loadDaemonConfig = func(string) (config.Config, error) {
		calls = append(calls, "load")
		return config.Config{}, errors.New("stop here")
	}
	return &calls
}

func TestDaemonHardensBeforeLoadingConfig(t *testing.T) {
	calls := stubDaemonSeams(t, nil)
	cmd := newDaemonCmd()
	cmd.SetArgs(nil)
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "stop here") {
		t.Fatalf("err = %v", err)
	}
	if got := strings.Join(*calls, ","); got != "harden,load" {
		t.Fatalf("calls = %s, want harden,load", got)
	}
}

func TestDaemonHardenFailureIsFatal(t *testing.T) {
	calls := stubDaemonSeams(t, errors.New("prctl failed"))
	cmd := newDaemonCmd()
	cmd.SetArgs(nil)
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "harden daemon process") {
		t.Fatalf("err = %v", err)
	}
	if got := strings.Join(*calls, ","); got != "harden" {
		t.Fatalf("calls = %s, want harden only", got)
	}
}
