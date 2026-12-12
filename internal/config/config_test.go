package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func write(t *testing.T, s string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestDefaultsWhenMissing(t *testing.T) {
	c, err := Load(filepath.Join(t.TempDir(), "nope.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if c.Listen != "127.0.0.1:7317" {
		t.Errorf("listen %q", c.Listen)
	}
	if time.Duration(c.Timeouts.Approval) != 60*time.Second ||
		time.Duration(c.Timeouts.SecretCache) != 5*time.Minute ||
		time.Duration(c.Timeouts.BackendIdle) != 10*time.Minute ||
		time.Duration(c.Timeouts.Elicitation) != 10*time.Minute ||
		time.Duration(c.PruneAfter) != 720*time.Hour {
		t.Errorf("bad durations %+v %v", c.Timeouts, c.PruneAfter)
	}
	if c.Approval.Headless != "deny" || c.Approval.MaxDenials != 3 {
		t.Errorf("approval %+v", c.Approval)
	}
	if !c.Providers.Keyring.Enabled {
		t.Error("keyring should default enabled")
	}
}

func TestOverridesAndPartialKeepDefaults(t *testing.T) {
	c, err := Load(write(t, "listen = \"127.0.0.1:9\"\n[timeouts]\napproval = \"5s\"\n[providers.keyring]\nenabled = false\n"))
	if err != nil {
		t.Fatal(err)
	}
	if c.Listen != "127.0.0.1:9" || time.Duration(c.Timeouts.Approval) != 5*time.Second {
		t.Errorf("%+v", c)
	}
	if time.Duration(c.Timeouts.SecretCache) != 5*time.Minute {
		t.Error("unset timeout lost default")
	}
	if c.Providers.Keyring.Enabled {
		t.Error("keyring override ignored")
	}
}

func TestUnknownKeyRejected(t *testing.T) {
	if _, err := Load(write(t, "bogus = 1\n")); err == nil {
		t.Fatal("want error")
	}
}

func TestHeadlessValueValidated(t *testing.T) {
	_, err := Load(write(t, "[approval]\nheadless = \"maybe\"\n"))
	if err == nil || !strings.Contains(err.Error(), "approval.headless") {
		t.Fatalf("got %v", err)
	}
}

func TestOnePasswordAuthValidated(t *testing.T) {
	_, err := Load(write(t, "[providers.onepassword]\nauth = \"x\"\n"))
	if err == nil || !strings.Contains(err.Error(), "providers.onepassword.auth") {
		t.Fatalf("got %v", err)
	}
}

func TestBadDuration(t *testing.T) {
	if _, err := Load(write(t, "prune_after = \"soon\"\n")); err == nil {
		t.Fatal("want error")
	}
}
