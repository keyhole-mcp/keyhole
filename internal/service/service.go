// Package service installs the keyhole daemon as a systemd user service
// (Linux) or a launchd LaunchAgent (macOS).
package service

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const (
	unitName    = "keyhole.service"
	launchLabel = "fi.mahe.keyhole"
	// ImportEnvironmentCmd is the hint printed when the user systemd
	// environment lacks the display variables the approval dialog needs.
	ImportEnvironmentCmd = "systemctl --user import-environment DISPLAY WAYLAND_DISPLAY XAUTHORITY"
)

// Options injects the command execution and hint output; zero values use
// os/exec and discard hints.
type Options struct {
	// Runner runs a command and reports failure.
	Runner func(name string, args ...string) error
	// Output runs a command and returns its stdout (also on failure, when any).
	Output func(name string, args ...string) ([]byte, error)
	// Hint receives advice for the user.
	Hint io.Writer
}

func (o Options) withDefaults() Options {
	if o.Runner == nil {
		o.Runner = func(name string, args ...string) error {
			out, err := exec.Command(name, args...).CombinedOutput()
			return cmdError(name, args, out, err)
		}
	}
	if o.Output == nil {
		o.Output = func(name string, args ...string) ([]byte, error) {
			var stderr bytes.Buffer
			cmd := exec.Command(name, args...)
			cmd.Stderr = &stderr
			out, err := cmd.Output()
			return out, cmdError(name, args, stderr.Bytes(), err)
		}
	}
	if o.Hint == nil {
		o.Hint = io.Discard
	}
	return o
}

func cmdError(name string, args []string, out []byte, err error) error {
	if err == nil {
		return nil
	}
	msg := strings.TrimSpace(string(out))
	if msg == "" {
		return fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
	}
	return fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, msg)
}

// writeFile writes content (0644, directories 0755; these files hold no
// secrets) and reports whether an existing file had different content.
func writeFile(path string, content []byte) (changed bool, err error) {
	old, rerr := os.ReadFile(path)
	if rerr == nil && bytes.Equal(old, content) {
		return false, nil
	}
	if rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
		return false, rerr
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return false, err
	}
	if err := os.WriteFile(path, content, 0o644); err != nil {
		return false, err
	}
	return rerr == nil, nil
}

func removeFile(path string) (existed bool, err error) {
	err = os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// quoteSystemd quotes s for a systemd unit word when needed and doubles %
// (specifiers). In an ExecStart line $ is doubled too (variable expansion).
func quoteSystemd(s string, execLine, force bool) string {
	s = strings.ReplaceAll(s, "%", "%%")
	if execLine {
		s = strings.ReplaceAll(s, "$", "$$")
	}
	if !force && !strings.ContainsAny(s, " \t\n\"'\\;") {
		return s
	}
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	s = strings.ReplaceAll(s, "\n", `\n`)
	s = strings.ReplaceAll(s, "\t", `\t`)
	return `"` + s + `"`
}

func renderSystemd(exe, pathEnv string) []byte {
	var b strings.Builder
	b.WriteString("[Unit]\nDescription=keyhole MCP proxy daemon\n[Service]\nType=notify\n")
	if pathEnv != "" {
		fmt.Fprintf(&b, "Environment=%s\n", quoteSystemd("PATH="+pathEnv, false, true))
	}
	fmt.Fprintf(&b, "ExecStart=%s daemon\n", quoteSystemd(exe, true, false))
	b.WriteString("Restart=on-failure\nRestartSec=2\n[Install]\nWantedBy=default.target\n")
	return []byte(b.String())
}

func xmlEscape(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func renderPlist(exe, pathEnv, logPath string) []byte {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
`)
	str := func(key, val string) {
		fmt.Fprintf(&b, "\t<key>%s</key>\n\t<string>%s</string>\n", key, xmlEscape(val))
	}
	str("Label", launchLabel)
	fmt.Fprintf(&b, "\t<key>ProgramArguments</key>\n\t<array>\n\t\t<string>%s</string>\n\t\t<string>daemon</string>\n\t</array>\n", xmlEscape(exe))
	b.WriteString("\t<key>RunAtLoad</key>\n\t<true/>\n\t<key>KeepAlive</key>\n\t<true/>\n")
	if pathEnv != "" {
		fmt.Fprintf(&b, "\t<key>EnvironmentVariables</key>\n\t<dict>\n\t\t<key>PATH</key>\n\t\t<string>%s</string>\n\t</dict>\n", xmlEscape(pathEnv))
	}
	str("StandardOutPath", logPath)
	str("StandardErrorPath", logPath)
	b.WriteString("</dict>\n</plist>\n")
	return []byte(b.String())
}

func installSystemd(unitPath string, content []byte, opts Options) error {
	opts = opts.withDefaults()
	changed, err := writeFile(unitPath, content)
	if err != nil {
		return fmt.Errorf("write unit: %w", err)
	}
	if err := opts.Runner("systemctl", "--user", "daemon-reload"); err != nil {
		return err
	}
	if err := opts.Runner("systemctl", "--user", "enable", "--now", unitName); err != nil {
		return err
	}
	if changed {
		if err := opts.Runner("systemctl", "--user", "restart", unitName); err != nil {
			return err
		}
	}
	out, err := opts.Output("systemctl", "--user", "show-environment")
	if err != nil {
		return nil // the hint is best effort
	}
	if !hasEnv(out, "DISPLAY") && !hasEnv(out, "WAYLAND_DISPLAY") {
		fmt.Fprintf(opts.Hint, "DISPLAY and WAYLAND_DISPLAY are not set in the systemd user environment; approval dialogs need them. Run:\n  %s\n", ImportEnvironmentCmd)
	}
	return nil
}

func hasEnv(out []byte, name string) bool {
	for _, l := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(l, name+"=") {
			return true
		}
	}
	return false
}

func uninstallSystemd(unitPath string, opts Options) error {
	opts = opts.withDefaults()
	existed := exists(unitPath)
	if err := opts.Runner("systemctl", "--user", "disable", "--now", unitName); err != nil && existed {
		return err
	}
	if _, err := removeFile(unitPath); err != nil {
		return err
	}
	if err := opts.Runner("systemctl", "--user", "daemon-reload"); err != nil && existed {
		return err
	}
	return nil
}

func statusSystemd(unitPath string, opts Options) (string, error) {
	opts = opts.withDefaults()
	out, _ := opts.Output("systemctl", "--user", "is-active", unitName) // non-zero when inactive
	state := strings.TrimSpace(string(out))
	if state == "" {
		state = "unknown"
	}
	file := "unit file: not installed"
	if exists(unitPath) {
		file = "unit file: " + unitPath
	}
	return fmt.Sprintf("%s: %s\n%s\n", unitName, state, file), nil
}

func launchTarget(uid int) string { return fmt.Sprintf("gui/%d/%s", uid, launchLabel) }

func launchLoaded(uid int, opts Options) bool {
	_, err := opts.Output("launchctl", "print", launchTarget(uid))
	return err == nil
}

func installLaunchd(uid int, plistPath string, content []byte, opts Options) error {
	opts = opts.withDefaults()
	loaded := launchLoaded(uid, opts)
	changed, err := writeFile(plistPath, content)
	if err != nil {
		return fmt.Errorf("write plist: %w", err)
	}
	domain := fmt.Sprintf("gui/%d", uid)
	switch {
	case loaded && !changed:
		return opts.Runner("launchctl", "kickstart", "-k", launchTarget(uid))
	case loaded:
		if err := opts.Runner("launchctl", "bootout", launchTarget(uid)); err != nil {
			return err
		}
	}
	return opts.Runner("launchctl", "bootstrap", domain, plistPath)
}

func uninstallLaunchd(uid int, plistPath string, opts Options) error {
	opts = opts.withDefaults()
	if launchLoaded(uid, opts) {
		if err := opts.Runner("launchctl", "bootout", launchTarget(uid)); err != nil {
			return err
		}
	}
	_, err := removeFile(plistPath)
	return err
}

func statusLaunchd(uid int, plistPath string, opts Options) (string, error) {
	opts = opts.withDefaults()
	state := "not loaded"
	if launchLoaded(uid, opts) {
		state = "loaded"
	}
	file := "plist: not installed"
	if exists(plistPath) {
		file = "plist: " + plistPath
	}
	return fmt.Sprintf("%s: %s\n%s\n", launchLabel, state, file), nil
}
