package config

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/keyhole-mcp/keyhole/internal/subst"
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

func TestNonPositiveDurationsRejected(t *testing.T) {
	cases := map[string]string{
		"timeouts.approval":     "[timeouts]\napproval = \"0s\"\n",
		"timeouts.secret_cache": "[timeouts]\nsecret_cache = \"-1s\"\n",
		"timeouts.backend_idle": "[timeouts]\nbackend_idle = \"0s\"\n",
		"timeouts.elicitation":  "[timeouts]\nelicitation = \"-5m\"\n",
		"prune_after":           "prune_after = \"0s\"\n",
	}
	for key, body := range cases {
		_, err := Load(write(t, body))
		if err == nil || !strings.Contains(err.Error(), key+" must be > 0") {
			t.Errorf("%s: got %v", key, err)
		}
	}
}

func TestListenMustBeLoopback(t *testing.T) {
	for _, a := range []string{"0.0.0.0:7317", ":7317", "192.168.1.5:7317", "[::]:7317", "example.com:80", "127.0.0.1"} {
		_, err := Load(write(t, "listen = \""+a+"\"\n"))
		if err == nil || !strings.Contains(err.Error(), "listen") {
			t.Errorf("%s: %v", a, err)
		}
	}
	for _, a := range []string{"127.0.0.1:7317", "localhost:7317", "[::1]:7317", "127.0.0.2:1"} {
		if _, err := Load(write(t, "listen = \""+a+"\"\n")); err != nil {
			t.Errorf("%s: %v", a, err)
		}
	}
}

func TestLogLevel(t *testing.T) {
	c, err := Load(filepath.Join(t.TempDir(), "nope.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if c.LogLevel != "info" || c.SlogLevel() != slog.LevelInfo {
		t.Errorf("default log_level %q (%v)", c.LogLevel, c.SlogLevel())
	}
	for in, want := range map[string]slog.Level{"debug": slog.LevelDebug, "info": slog.LevelInfo, "warn": slog.LevelWarn, "error": slog.LevelError} {
		c, err := Load(write(t, `log_level = "`+in+`"`))
		if err != nil {
			t.Fatalf("%s: %v", in, err)
		}
		if c.SlogLevel() != want {
			t.Errorf("%s: level %v", in, c.SlogLevel())
		}
	}
	if _, err := Load(write(t, `log_level = "verbose"`)); err == nil || !strings.Contains(err.Error(), "log_level") {
		t.Fatalf("want log_level error, got %v", err)
	}
}

func TestProviderTable(t *testing.T) {
	for scheme, want := range map[string]string{"op": "onepassword", "op-env": "onepassword", "keyring": "keyring", "nope": ""} {
		if got := ProviderTable(scheme); got != want {
			t.Errorf("ProviderTable(%q) = %q, want %q", scheme, got, want)
		}
	}
	for _, scheme := range subst.KnownSchemes {
		if ProviderTable(scheme) == "" {
			t.Errorf("scheme %q has no provider table", scheme)
		}
	}
}

func TestNotificationsDefaultOn(t *testing.T) {
	c, err := Load(write(t, "listen = \"127.0.0.1:9\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if !c.Notifications.Desktop {
		t.Error("notifications.desktop defaults to false")
	}
}

func TestNotificationsOff(t *testing.T) {
	c, err := Load(write(t, "[notifications]\ndesktop = false\n"))
	if err != nil {
		t.Fatal(err)
	}
	if c.Notifications.Desktop {
		t.Error("notifications.desktop = false was ignored")
	}
}

func TestNotificationsUnknownKey(t *testing.T) {
	if _, err := Load(write(t, "[notifications]\nfoo = 1\n")); err == nil {
		t.Fatal("unknown key in [notifications] accepted")
	}
}
