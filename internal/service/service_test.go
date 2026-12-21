package service

import (
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeSys records commands and answers Output calls from a table.
type fakeSys struct {
	calls   []string
	outputs map[string]string // command -> output
	failing map[string]bool   // command -> returns error
	failMsg string            // error text for failing commands
}

func (f *fakeSys) opts(hint io.Writer) Options {
	return Options{
		Runner: func(name string, args ...string) error {
			c := name + " " + strings.Join(args, " ")
			f.calls = append(f.calls, c)
			if f.failing[c] {
				return f.err()
			}
			return nil
		},
		Output: func(name string, args ...string) ([]byte, error) {
			c := name + " " + strings.Join(args, " ")
			f.calls = append(f.calls, c)
			var err error
			if f.failing[c] {
				err = f.err()
			}
			return []byte(f.outputs[c]), err
		},
		Hint: hint,
	}
}

func (f *fakeSys) err() error {
	if f.failMsg != "" {
		return errors.New(f.failMsg)
	}
	return errors.New("failed")
}

const showEnv = "systemctl --user show-environment"

func TestRenderSystemdUnit(t *testing.T) {
	got := mustSystemd(t, "/opt/keyhole/keyhole", "/usr/bin:/home/u/.local/bin")
	want := `[Unit]
Description=keyhole MCP proxy daemon
[Service]
Type=notify
Environment="PATH=/usr/bin:/home/u/.local/bin"
ExecStart=/opt/keyhole/keyhole daemon
Restart=on-failure
RestartSec=2
LimitCORE=0
[Install]
WantedBy=default.target
`
	if got != want {
		t.Fatalf("unit mismatch:\n%s\nwant:\n%s", got, want)
	}
}

func mustSystemd(t *testing.T, exe, path string) string {
	t.Helper()
	b, err := renderSystemd(exe, path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestRenderSystemdQuoting(t *testing.T) {
	for _, c := range []struct{ exe, path, execLine, envLine string }{
		{"/opt/my apps/100%/keyhole", "/a b:/c%d", `ExecStart="/opt/my apps/100%%/keyhole" daemon`, `Environment="PATH=/a b:/c%%d"`},
		{"/a$b/k", `/a$b:/c\d`, `ExecStart=/a$$b/k daemon`, `Environment="PATH=/a$b:/c\\d"`},
		{`/a\b`, "/x", `ExecStart="/a\\b" daemon`, ""},
		{`/a"b`, "/x", `ExecStart="/a\"b" daemon`, ""},
		{"/a;b", "/x", `ExecStart="/a;b" daemon`, ""},
		{"/a'b", "/x", `ExecStart="/a'b" daemon`, ""},
	} {
		got := mustSystemd(t, c.exe, c.path)
		if !strings.Contains(got, c.execLine+"\n") {
			t.Errorf("exe %q: want line %q in:\n%s", c.exe, c.execLine, got)
		}
		if c.envLine != "" && !strings.Contains(got, c.envLine+"\n") {
			t.Errorf("path %q: want line %q in:\n%s", c.path, c.envLine, got)
		}
	}
	if strings.Contains(mustSystemd(t, "/x/keyhole", ""), "Environment=") {
		t.Error("empty PATH must omit Environment")
	}
}

func TestRenderRejectsControlCharacters(t *testing.T) {
	for _, bad := range []string{"/a\nExecStartPost=/evil", "/a\rb", "/a\x00b", "/a\x7fb"} {
		if _, err := renderSystemd(bad, "/usr/bin"); err == nil {
			t.Errorf("exe %q accepted", bad)
		}
		if _, err := renderSystemd("/x/k", bad); err == nil {
			t.Errorf("PATH %q accepted", bad)
		}
		if _, err := renderPlist(bad, "/usr/bin", "/log"); err == nil {
			t.Errorf("plist exe %q accepted", bad)
		}
	}
}

func TestSanitizePath(t *testing.T) {
	for in, want := range map[string]string{
		"/usr/bin:/bin":          "/usr/bin:/bin",
		"/usr/bin::/bin:":        "/usr/bin:/bin",
		".:/usr/bin:bin:~/x:/ok": "/usr/bin:/ok",
		"":                       "",
		"rel:.":                  "",
	} {
		if got := sanitizePath(in); got != want {
			t.Errorf("sanitizePath(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRenderPlist(t *testing.T) {
	b, err := renderPlist("/opt/a&b/<keyhole>", "/usr/bin:/opt/x&y", "/Users/u/Library/Logs/keyhole.log")
	if err != nil {
		t.Fatal(err)
	}
	var v struct{}
	if err = xml.Unmarshal(b, &v); err != nil {
		t.Fatalf("plist is not XML: %v\n%s", err, b)
	}
	s := string(b)
	for _, want := range []string{
		"<string>io.github.keyhole-mcp.keyhole</string>",
		"<string>/opt/a&amp;b/&lt;keyhole&gt;</string>",
		"<string>daemon</string>",
		"<key>RunAtLoad</key>", "<key>KeepAlive</key>",
		"<key>SoftResourceLimits</key>\n\t<dict>\n\t\t<key>Core</key>\n\t\t<integer>0</integer>\n\t</dict>",
		"<key>HardResourceLimits</key>\n\t<dict>\n\t\t<key>Core</key>\n\t\t<integer>0</integer>\n\t</dict>",
		"<key>PATH</key>", "<string>/usr/bin:/opt/x&amp;y</string>",
		"<key>StandardOutPath</key>", "<key>StandardErrorPath</key>",
		"/Users/u/Library/Logs/keyhole.log",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("plist missing %q:\n%s", want, s)
		}
	}
}

func TestInstallSystemdFresh(t *testing.T) {
	dir := t.TempDir()
	unit := filepath.Join(dir, "sub", "systemd", "user", "keyhole.service")
	f := &fakeSys{outputs: map[string]string{showEnv: "DISPLAY=:0\nHOME=/h\n"}}
	var hint bytes.Buffer
	if err := installSystemd(unit, []byte("unit-v1"), f.opts(&hint)); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"systemctl --user daemon-reload",
		"systemctl --user enable --now keyhole.service",
		showEnv,
	}
	if strings.Join(f.calls, "|") != strings.Join(want, "|") {
		t.Fatalf("calls = %q, want %q", f.calls, want)
	}
	if b, _ := os.ReadFile(unit); string(b) != "unit-v1" {
		t.Errorf("unit content = %q", b)
	}
	if st, _ := os.Stat(unit); st.Mode().Perm() != 0o644 {
		t.Errorf("mode = %v", st.Mode().Perm())
	}
	if hint.Len() != 0 {
		t.Errorf("unexpected hint: %q", hint.String())
	}
}

func TestInstallSystemdReinstallAlwaysRestarts(t *testing.T) {
	unit := filepath.Join(t.TempDir(), "keyhole.service")
	if err := os.WriteFile(unit, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"systemctl --user daemon-reload",
		"systemctl --user enable --now keyhole.service",
		"systemctl --user restart keyhole.service",
		showEnv,
	}
	// Changed, then unchanged (a replaced binary at the same path).
	for _, content := range []string{"new", "new"} {
		f := &fakeSys{outputs: map[string]string{showEnv: "WAYLAND_DISPLAY=wayland-0\n"}}
		if err := installSystemd(unit, []byte(content), f.opts(nil)); err != nil {
			t.Fatal(err)
		}
		if strings.Join(f.calls, "|") != strings.Join(want, "|") {
			t.Fatalf("calls = %q, want %q", f.calls, want)
		}
	}
}

func TestInstallSystemdDisplayHint(t *testing.T) {
	const hintCmd = "systemctl --user import-environment DISPLAY WAYLAND_DISPLAY XAUTHORITY"
	for name, out := range map[string]string{
		"missing":      "HOME=/h\nPATH=/bin\n",
		"only-similar": "NODISPLAY=1\n",
		"empty":        "",
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeSys{outputs: map[string]string{showEnv: out}}
			var hint bytes.Buffer
			if err := installSystemd(filepath.Join(t.TempDir(), "k.service"), []byte("u"), f.opts(&hint)); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(hint.String(), hintCmd) {
				t.Errorf("hint = %q", hint.String())
			}
			// The dialog reads the user manager environment live, so the
			// hint must not ask for a restart.
			if !strings.Contains(hint.String(), "no restart") || strings.Contains(hint.String(), "systemctl --user restart") {
				t.Errorf("hint should say no restart is needed: %q", hint.String())
			}
		})
	}
	// show-environment failing: no hint, no error.
	f := &fakeSys{failing: map[string]bool{showEnv: true}}
	var hint bytes.Buffer
	if err := installSystemd(filepath.Join(t.TempDir(), "k.service"), []byte("u"), f.opts(&hint)); err != nil {
		t.Fatal(err)
	}
	if hint.Len() != 0 {
		t.Errorf("hint on failure: %q", hint.String())
	}
}

func TestInstallSystemdCommandFailure(t *testing.T) {
	f := &fakeSys{failing: map[string]bool{"systemctl --user enable --now keyhole.service": true}}
	if err := installSystemd(filepath.Join(t.TempDir(), "k.service"), []byte("u"), f.opts(nil)); err == nil {
		t.Fatal("want error")
	}
}

func TestUninstallSystemd(t *testing.T) {
	unit := filepath.Join(t.TempDir(), "keyhole.service")
	if err := os.WriteFile(unit, []byte("u"), 0o644); err != nil {
		t.Fatal(err)
	}
	f := &fakeSys{}
	if err := uninstallSystemd(unit, f.opts(nil)); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"systemctl --user disable --now keyhole.service",
		"systemctl --user daemon-reload",
	}
	if strings.Join(f.calls, "|") != strings.Join(want, "|") {
		t.Fatalf("calls = %q", f.calls)
	}
	if _, err := os.Stat(unit); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("unit still present: %v", err)
	}
	// Missing unit is not an error, even when disable fails.
	f = &fakeSys{failing: map[string]bool{"systemctl --user disable --now keyhole.service": true}}
	if err := uninstallSystemd(unit, f.opts(nil)); err != nil {
		t.Fatalf("missing unit: %v", err)
	}
}

func TestStatusSystemd(t *testing.T) {
	unit := filepath.Join(t.TempDir(), "keyhole.service")
	f := &fakeSys{outputs: map[string]string{"systemctl --user is-active keyhole.service": "inactive\n"},
		failing: map[string]bool{"systemctl --user is-active keyhole.service": true}}
	s, err := statusSystemd(unit, f.opts(nil))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(s, "inactive") || !strings.Contains(s, "not installed") {
		t.Errorf("status = %q", s)
	}
	_ = os.WriteFile(unit, []byte("u"), 0o644)
	s, _ = statusSystemd(unit, f.opts(nil))
	if !strings.Contains(s, unit) || strings.Contains(s, "not installed") {
		t.Errorf("status = %q", s)
	}
}

const plistLabel = "gui/501/io.github.keyhole-mcp.keyhole"
const lcPrint = "launchctl print " + plistLabel

// The LaunchAgent label before the repository moved to the keyhole-mcp org.
const legacyTarget = "gui/501/io.github.mahe-fi.keyhole"
const legacyBootout = "launchctl bootout " + legacyTarget

// notLoadedLegacy makes the legacy bootout fail as launchctl does for an
// agent that is not loaded.
func notLoadedLegacy(f *fakeSys) *fakeSys {
	if f.failing == nil {
		f.failing = map[string]bool{}
	}
	f.failing[legacyBootout] = true
	f.failMsg = "Boot-out failed: 3: No such process"
	return f
}

func TestInstallLaunchd(t *testing.T) {
	plist := filepath.Join(t.TempDir(), "LaunchAgents", "io.github.keyhole-mcp.keyhole.plist")
	// Fresh: not loaded.
	f := notLoadedLegacy(&fakeSys{failing: map[string]bool{lcPrint: true}})
	if err := installLaunchd(501, plist, []byte("v1"), f.opts(nil)); err != nil {
		t.Fatal(err)
	}
	want := []string{legacyBootout, lcPrint, "launchctl bootstrap gui/501 " + plist}
	if strings.Join(f.calls, "|") != strings.Join(want, "|") {
		t.Fatalf("fresh calls = %q", f.calls)
	}
	// Loaded, unchanged: kickstart.
	f = notLoadedLegacy(&fakeSys{})
	if err := installLaunchd(501, plist, []byte("v1"), f.opts(nil)); err != nil {
		t.Fatal(err)
	}
	want = []string{legacyBootout, lcPrint, "launchctl kickstart -k " + plistLabel}
	if strings.Join(f.calls, "|") != strings.Join(want, "|") {
		t.Fatalf("unchanged calls = %q", f.calls)
	}
	// Loaded, changed: bootout then bootstrap.
	f = notLoadedLegacy(&fakeSys{})
	if err := installLaunchd(501, plist, []byte("v2"), f.opts(nil)); err != nil {
		t.Fatal(err)
	}
	want = []string{legacyBootout, lcPrint, "launchctl bootout " + plistLabel, "launchctl bootstrap gui/501 " + plist}
	if strings.Join(f.calls, "|") != strings.Join(want, "|") {
		t.Fatalf("changed calls = %q", f.calls)
	}
}

func TestInstallLaunchdMigratesLegacyAgent(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "LaunchAgents")
	plist := filepath.Join(dir, "io.github.keyhole-mcp.keyhole.plist")
	legacy := filepath.Join(dir, "io.github.mahe-fi.keyhole.plist")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Legacy agent loaded with its plist: unloaded and removed before the
	// new agent starts, so the two never run side by side.
	_ = os.WriteFile(legacy, []byte("old"), 0o644)
	var hint bytes.Buffer
	f := &fakeSys{failing: map[string]bool{lcPrint: true}}
	if err := installLaunchd(501, plist, []byte("v1"), f.opts(&hint)); err != nil {
		t.Fatal(err)
	}
	want := []string{legacyBootout, lcPrint, "launchctl bootstrap gui/501 " + plist}
	if strings.Join(f.calls, "|") != strings.Join(want, "|") {
		t.Fatalf("calls = %q", f.calls)
	}
	if exists(legacy) {
		t.Error("legacy plist still present")
	}
	if !strings.Contains(hint.String(), "io.github.mahe-fi.keyhole") {
		t.Errorf("hint = %q, want it to name the removed legacy agent", hint.String())
	}

	// Legacy plist left over but the agent is not loaded: still removed.
	_ = os.WriteFile(legacy, []byte("old"), 0o644)
	f = notLoadedLegacy(&fakeSys{})
	if err := installLaunchd(501, plist, []byte("v1"), f.opts(nil)); err != nil {
		t.Fatal(err)
	}
	if exists(legacy) {
		t.Error("legacy plist still present when not loaded")
	}

	// Nothing legacy: no hint.
	hint.Reset()
	f = notLoadedLegacy(&fakeSys{})
	if err := installLaunchd(501, plist, []byte("v1"), f.opts(&hint)); err != nil {
		t.Fatal(err)
	}
	if hint.Len() != 0 {
		t.Errorf("hint = %q, want none without a legacy agent", hint.String())
	}

	// Legacy bootout fails otherwise: the install stops before touching the
	// new agent, and the legacy plist is kept.
	_ = os.WriteFile(legacy, []byte("old"), 0o644)
	f = &fakeSys{failing: map[string]bool{legacyBootout: true}, failMsg: "permission denied"}
	if err := installLaunchd(501, plist, []byte("v2"), f.opts(nil)); err == nil {
		t.Fatal("want error")
	}
	if strings.Join(f.calls, "|") != legacyBootout {
		t.Fatalf("calls after failed legacy bootout = %q", f.calls)
	}
	if !exists(legacy) {
		t.Error("legacy plist removed despite failure")
	}
}

func TestUninstallAndStatusLaunchd(t *testing.T) {
	plist := filepath.Join(t.TempDir(), "k.plist")
	_ = os.WriteFile(plist, []byte("p"), 0o644)
	bootout := "launchctl bootout " + plistLabel
	f := notLoadedLegacy(&fakeSys{})
	if err := uninstallLaunchd(501, plist, f.opts(nil)); err != nil {
		t.Fatal(err)
	}
	if strings.Join(f.calls, "|") != bootout+"|"+legacyBootout {
		t.Fatalf("calls = %q", f.calls)
	}
	if _, err := os.Stat(plist); !errors.Is(err, os.ErrNotExist) {
		t.Error("plist still present")
	}
	// Not loaded is tolerated.
	f = notLoadedLegacy(&fakeSys{failing: map[string]bool{bootout: true}})
	if err := uninstallLaunchd(501, plist, f.opts(nil)); err != nil {
		t.Fatal(err)
	}
	// Other failures are returned and the plist is kept.
	_ = os.WriteFile(plist, []byte("p"), 0o644)
	f = &fakeSys{failing: map[string]bool{bootout: true}, failMsg: "permission denied"}
	if err := uninstallLaunchd(501, plist, f.opts(nil)); err == nil {
		t.Fatal("want error")
	}
	if !exists(plist) {
		t.Error("plist removed despite failure")
	}
	f = &fakeSys{failing: map[string]bool{lcPrint: true}}
	s, err := statusLaunchd(501, plist, f.opts(nil))
	if err != nil || !strings.Contains(s, "not loaded") {
		t.Errorf("status = %q, %v", s, err)
	}
}

func TestUninstallLaunchdRemovesLegacyAgent(t *testing.T) {
	dir := t.TempDir()
	plist := filepath.Join(dir, "io.github.keyhole-mcp.keyhole.plist")
	legacy := filepath.Join(dir, "io.github.mahe-fi.keyhole.plist")
	_ = os.WriteFile(plist, []byte("p"), 0o644)
	_ = os.WriteFile(legacy, []byte("old"), 0o644)
	f := &fakeSys{}
	if err := uninstallLaunchd(501, plist, f.opts(nil)); err != nil {
		t.Fatal(err)
	}
	if exists(plist) || exists(legacy) {
		t.Error("plists still present")
	}
	// A failing legacy bootout is reported and keeps the legacy plist.
	_ = os.WriteFile(legacy, []byte("old"), 0o644)
	f = &fakeSys{failing: map[string]bool{legacyBootout: true}, failMsg: "permission denied"}
	if err := uninstallLaunchd(501, plist, f.opts(nil)); err == nil {
		t.Fatal("want error")
	}
	if !exists(legacy) {
		t.Error("legacy plist removed despite failure")
	}
}
