// Package service installs the keyhole daemon as a systemd user service
// (Linux) or a launchd LaunchAgent (macOS).
package service

import (
	"bytes"
	"context"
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
	launchLabel = "io.github.keyhole-mcp.keyhole"
	// legacyLaunchLabel is the LaunchAgent label from before the repository
	// moved to the keyhole-mcp org. Install and uninstall unload it and
	// remove its plist, so an upgraded Mac never runs two agents.
	legacyLaunchLabel = "io.github.mahe-fi.keyhole"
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
			out, err := exec.CommandContext(context.Background(), name, args...).CombinedOutput()
			return cmdError(name, args, out, err)
		}
	}
	if o.Output == nil {
		o.Output = func(name string, args ...string) ([]byte, error) {
			var stderr bytes.Buffer
			cmd := exec.CommandContext(context.Background(), name, args...)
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
// secrets). existed reports a file already there; changed that it differed.
func writeFile(path string, content []byte) (existed, changed bool, err error) {
	old, rerr := os.ReadFile(path)
	if rerr == nil && bytes.Equal(old, content) {
		return true, false, nil
	}
	if rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
		return false, false, rerr
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return false, false, err
	}
	if err := os.WriteFile(path, content, 0o644); err != nil {
		return false, false, err
	}
	return rerr == nil, rerr == nil, nil
}

// sanitizePath keeps only the absolute entries of a PATH value; empty and
// relative entries (".", "bin", "~/x") would resolve against the service's
// working directory.
func sanitizePath(p string) string {
	var keep []string
	for _, e := range strings.Split(p, ":") {
		if filepath.IsAbs(e) {
			keep = append(keep, e)
		}
	}
	return strings.Join(keep, ":")
}

// checkPlain rejects control characters, which could inject lines into a
// unit file or are invalid in XML.
func checkPlain(what, s string) error {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("%s contains a control character", what)
		}
	}
	return nil
}

func checkInputs(exe, pathEnv string) error {
	if err := checkPlain("executable path", exe); err != nil {
		return err
	}
	return checkPlain("PATH", pathEnv)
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

func renderSystemd(exe, pathEnv string) ([]byte, error) {
	if err := checkInputs(exe, pathEnv); err != nil {
		return nil, err
	}
	var b strings.Builder
	b.WriteString("[Unit]\nDescription=keyhole MCP proxy daemon\n[Service]\nType=notify\n")
	if pathEnv != "" {
		fmt.Fprintf(&b, "Environment=%s\n", quoteSystemd("PATH="+pathEnv, false, true))
	}
	fmt.Fprintf(&b, "ExecStart=%s daemon\n", quoteSystemd(exe, true, false))
	b.WriteString("Restart=on-failure\nRestartSec=2\nLimitCORE=0\n[Install]\nWantedBy=default.target\n")
	return []byte(b.String()), nil
}

func xmlEscape(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func renderPlist(exe, pathEnv, logPath string) ([]byte, error) {
	if err := checkInputs(exe, pathEnv); err != nil {
		return nil, err
	}
	if err := checkPlain("log path", logPath); err != nil {
		return nil, err
	}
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
	for _, k := range []string{"SoftResourceLimits", "HardResourceLimits"} {
		fmt.Fprintf(&b, "\t<key>%s</key>\n\t<dict>\n\t\t<key>Core</key>\n\t\t<integer>0</integer>\n\t</dict>\n", k)
	}
	if pathEnv != "" {
		fmt.Fprintf(&b, "\t<key>EnvironmentVariables</key>\n\t<dict>\n\t\t<key>PATH</key>\n\t\t<string>%s</string>\n\t</dict>\n", xmlEscape(pathEnv))
	}
	str("StandardOutPath", logPath)
	str("StandardErrorPath", logPath)
	b.WriteString("</dict>\n</plist>\n")
	return []byte(b.String()), nil
}

func installSystemd(unitPath string, content []byte, opts Options) error {
	opts = opts.withDefaults()
	existed, _, err := writeFile(unitPath, content)
	if err != nil {
		return fmt.Errorf("write unit: %w", err)
	}
	if err := opts.Runner("systemctl", "--user", "daemon-reload"); err != nil {
		return err
	}
	if err := opts.Runner("systemctl", "--user", "enable", "--now", unitName); err != nil {
		return err
	}
	if existed { // a replaced binary at the same path needs a restart too
		if err := opts.Runner("systemctl", "--user", "restart", unitName); err != nil {
			return err
		}
	}
	out, err := opts.Output("systemctl", "--user", "show-environment")
	if err != nil {
		return nil // the hint is best effort
	}
	if !hasEnv(out, "DISPLAY") && !hasEnv(out, "WAYLAND_DISPLAY") {
		fmt.Fprintf(opts.Hint, "DISPLAY and WAYLAND_DISPLAY are not set in the systemd user environment yet; approval dialogs need them. Most desktops export them at login. Otherwise run (no restart of keyhole needed, each dialog reads them anew):\n  %s\n", ImportEnvironmentCmd)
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

// removeLegacyLaunchd unloads the agent under legacyLaunchLabel and removes
// its plist, which sits next to plistPath. An agent that is not loaded is
// fine; any other bootout failure is returned and the plist is kept.
func removeLegacyLaunchd(uid int, plistPath string, opts Options) error {
	booted := true
	if err := opts.Runner("launchctl", "bootout", fmt.Sprintf("gui/%d/%s", uid, legacyLaunchLabel)); err != nil {
		if !notLoaded(err) {
			return fmt.Errorf("unload old LaunchAgent %s: %w", legacyLaunchLabel, err)
		}
		booted = false
	}
	legacy := filepath.Join(filepath.Dir(plistPath), legacyLaunchLabel+".plist")
	removed, err := removeFile(legacy)
	if err != nil {
		return fmt.Errorf("remove old LaunchAgent plist: %w", err)
	}
	if booted || removed {
		_, _ = fmt.Fprintf(opts.Hint, "Removed the old LaunchAgent %s (now %s).\n", legacyLaunchLabel, launchLabel)
	}
	return nil
}

func launchLoaded(uid int, opts Options) bool {
	_, err := opts.Output("launchctl", "print", launchTarget(uid))
	return err == nil
}

func installLaunchd(uid int, plistPath string, content []byte, opts Options) error {
	opts = opts.withDefaults()
	if err := removeLegacyLaunchd(uid, plistPath, opts); err != nil {
		return err
	}
	loaded := launchLoaded(uid, opts)
	_, changed, err := writeFile(plistPath, content)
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
	if err := opts.Runner("launchctl", "bootout", launchTarget(uid)); err != nil && !notLoaded(err) {
		return err
	}
	if _, err := removeFile(plistPath); err != nil {
		return err
	}
	return removeLegacyLaunchd(uid, plistPath, opts)
}

// notLoaded recognizes launchctl's failure for an agent that is not loaded
// (exit 3 or 113, "No such process", "Could not find service").
func notLoaded(err error) bool {
	var ee *exec.ExitError
	if errors.As(err, &ee) && (ee.ExitCode() == 3 || ee.ExitCode() == 113) {
		return true
	}
	m := strings.ToLower(err.Error())
	return strings.Contains(m, "no such process") || strings.Contains(m, "could not find service") || strings.Contains(m, "not loaded")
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
