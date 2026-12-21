//go:build linux

package notify

import (
	"context"
	"testing"
	"time"
)

func TestEscapeMarkup(t *testing.T) {
	if got := escapeMarkup(`a<b>&c`); got != "a&lt;b&gt;&amp;c" {
		t.Errorf("escapeMarkup = %q", got)
	}
}

func TestNotifyNoBus(t *testing.T) {
	n := dbusNotifier{addr: func() string { return "" }}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := time.Now()
	if err := n.Notify(ctx, "s", "b", false); err == nil {
		t.Fatal("Notify without a session bus returned nil")
	}
	if d := time.Since(start); d > 100*time.Millisecond {
		t.Errorf("Notify took %v", d)
	}
}
