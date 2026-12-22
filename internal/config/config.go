// Package config loads the keyhole daemon TOML configuration.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
)

// Duration is a time.Duration that decodes from strings such as "60s".
type Duration time.Duration

// UnmarshalText implements encoding.TextUnmarshaler.
func (d *Duration) UnmarshalText(b []byte) error {
	v, err := time.ParseDuration(string(b))
	if err != nil {
		return err
	}
	*d = Duration(v)
	return nil
}

// MarshalText implements encoding.TextMarshaler.
func (d Duration) MarshalText() ([]byte, error) {
	return []byte(time.Duration(d).String()), nil
}

// Config is the daemon configuration.
type Config struct {
	Listen    string          `toml:"listen"`
	Providers ProvidersConfig `toml:"providers"`
	Env       EnvConfig       `toml:"env"`
	Timeouts  TimeoutsConfig  `toml:"timeouts"`
	Approval  ApprovalConfig  `toml:"approval"`
	// Notifications configures desktop notifications for security events.
	Notifications NotificationsConfig `toml:"notifications"`
	PruneAfter    Duration            `toml:"prune_after"`
	// LogLevel is "debug", "info", "warn" or "error".
	LogLevel string `toml:"log_level"`
	// Testing is accepted only by integration builds; see testing_*.go.
	Testing *TestingConfig `toml:"testing"`
}

type ProvidersConfig struct {
	OnePassword OnePasswordConfig `toml:"onepassword"`
	Keyring     KeyringConfig     `toml:"keyring"`
}

type OnePasswordConfig struct {
	Enabled bool `toml:"enabled"`
	// Auth is "desktop" or "service-account".
	Auth                              string `toml:"auth"`
	Account                           string `toml:"account"`
	ServiceAccountTokenKeyringAccount string `toml:"service_account_token_keyring_account"`
}

type KeyringConfig struct {
	Enabled bool `toml:"enabled"`
}

// ProviderTable names the [providers.<name>] table that enables the provider
// of a reference scheme, or "" for an unknown scheme.
func ProviderTable(scheme string) string {
	switch scheme {
	case "op", "op-env":
		return "onepassword"
	case "keyring":
		return "keyring"
	}
	return ""
}

type EnvConfig struct {
	Inherit []string `toml:"inherit"`
}

type TimeoutsConfig struct {
	Approval    Duration `toml:"approval"`
	SecretCache Duration `toml:"secret_cache"`
	BackendIdle Duration `toml:"backend_idle"`
	Elicitation Duration `toml:"elicitation"`
}

// NotificationsConfig is the [notifications] table. Desktop false keeps
// security events in the log and the keyhole status list only.
type NotificationsConfig struct {
	Desktop bool `toml:"desktop"`
}

type ApprovalConfig struct {
	// Headless is "deny" or "cli".
	Headless   string `toml:"headless"`
	MaxDenials int    `toml:"max_denials"`
}

func defaults() Config {
	return Config{
		Listen:    "127.0.0.1:7317",
		Providers: ProvidersConfig{OnePassword: OnePasswordConfig{Auth: "desktop"}, Keyring: KeyringConfig{Enabled: true}},
		Timeouts: TimeoutsConfig{
			Approval:    Duration(60 * time.Second),
			SecretCache: Duration(5 * time.Minute),
			BackendIdle: Duration(10 * time.Minute),
			Elicitation: Duration(10 * time.Minute),
		},
		Approval:      ApprovalConfig{Headless: "deny", MaxDenials: 3},
		Notifications: NotificationsConfig{Desktop: true},
		PruneAfter:    Duration(720 * time.Hour),
		LogLevel:      "info",
	}
}

// Load reads the config at path. A missing file yields the defaults.
func Load(path string) (Config, error) {
	c := defaults()
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return c, nil
		}
		return Config{}, fmt.Errorf("read config: %w", err)
	}
	dec := toml.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		var se *toml.StrictMissingError
		if errors.As(err, &se) {
			return Config{}, fmt.Errorf("config %s: unknown key(s):\n%s", path, se.String())
		}
		return Config{}, fmt.Errorf("config %s: %w", path, err)
	}
	if err := c.validate(); err != nil {
		return Config{}, fmt.Errorf("config %s: %w", path, err)
	}
	return c, nil
}

func (c Config) validate() error {
	switch c.Approval.Headless {
	case "deny", "cli":
	default:
		return fmt.Errorf("approval.headless: must be \"deny\" or \"cli\", got %q", c.Approval.Headless)
	}
	switch c.Providers.OnePassword.Auth {
	case "desktop", "service-account":
	default:
		return fmt.Errorf("providers.onepassword.auth: must be \"desktop\" or \"service-account\", got %q", c.Providers.OnePassword.Auth)
	}
	for _, d := range []struct {
		key string
		v   Duration
	}{
		{"timeouts.approval", c.Timeouts.Approval},
		{"timeouts.secret_cache", c.Timeouts.SecretCache},
		{"timeouts.backend_idle", c.Timeouts.BackendIdle},
		{"timeouts.elicitation", c.Timeouts.Elicitation},
		{"prune_after", c.PruneAfter},
	} {
		if d.v <= 0 {
			return fmt.Errorf("%s must be > 0", d.key)
		}
	}
	if _, ok := logLevels[c.LogLevel]; !ok {
		return fmt.Errorf("log_level: must be \"debug\", \"info\", \"warn\" or \"error\", got %q", c.LogLevel)
	}
	if c.Approval.MaxDenials < 1 {
		return errors.New("approval.max_denials: must be >= 1")
	}
	if err := c.validateTesting(); err != nil {
		return err
	}
	if err := ValidateListen(c.Listen); err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	return nil
}

var logLevels = map[string]slog.Level{
	"debug": slog.LevelDebug,
	"info":  slog.LevelInfo,
	"warn":  slog.LevelWarn,
	"error": slog.LevelError,
}

// SlogLevel returns the slog level for LogLevel (Info if unset).
func (c Config) SlogLevel() slog.Level {
	if l, ok := logLevels[c.LogLevel]; ok {
		return l
	}
	return slog.LevelInfo
}

// ValidateListen requires host:port with host "localhost" or a loopback IP
// literal; the data plane must never be reachable from the network.
func ValidateListen(addr string) error {
	if addr == "" {
		return errors.New("must not be empty")
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("%q must be host:port: %w", addr, err)
	}
	if strings.EqualFold(host, "localhost") {
		return nil
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return nil
	}
	return fmt.Errorf("%q must bind a loopback address (127.0.0.0/8, ::1 or localhost)", addr)
}
