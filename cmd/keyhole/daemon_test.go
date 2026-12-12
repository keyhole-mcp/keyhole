package main

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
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
