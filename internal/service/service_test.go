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
}

func (f *fakeSys) opts(hint io.Writer) Options {
	return Options{
		Runner: func(name string, args ...string) error {
			c := name + " " + strings.Join(args, " ")
			f.calls = append(f.calls, c)
			if f.failing[c] {
				return errors.New("failed")
			}
			return nil
		},
		Output: func(name string, args ...string) ([]byte, error) {
			c := name + " " + strings.Join(args, " ")
			f.calls = append(f.calls, c)
			var err error
			if f.failing[c] {
				err = errors.New("failed")
			}
			return []byte(f.outputs[c]), err
		},
		Hint: hint,
	}
}

const showEnv = "systemctl --user show-environment"

func TestRenderSystemdUnit(t *testing.T) {
	got := string(renderSystemd("/opt/keyhole/keyhole", "/usr/bin:/home/u/.local/bin"))
	want := `[Unit]
Description=keyhole MCP proxy daemon
[Service]
Type=notify
Environment="PATH=/usr/bin:/home/u/.local/bin"
ExecStart=/opt/keyhole/keyhole daemon
Restart=on-failure
RestartSec=2
[Install]
WantedBy=default.target
`
	if got != want {
		t.Fatalf("unit mismatch:\n%s\nwant:\n%s", got, want)
	}
}

func TestRenderSystemdQuoting(t *testing.T) {
	got := string(renderSystemd("/opt/my apps/100%/keyhole", "/a b:/c%d"))
	if !strings.Contains(got, `ExecStart="/opt/my apps/100%%/keyhole" daemon`) {
		t.Errorf("ExecStart not quoted:\n%s", got)
	}
	if !strings.Contains(got, `Environment="PATH=/a b:/c%%d"`) {
		t.Errorf("PATH not escaped:\n%s", got)
	}
	if strings.Contains(string(renderSystemd("/x/keyhole", "")), "Environment=") {
		t.Error("empty PATH must omit Environment")
	}
}

func TestRenderPlist(t *testing.T) {
	b := renderPlist("/opt/a&b/<keyhole>", "/usr/bin:/opt/x&y", "/Users/u/Library/Logs/keyhole.log")
	var v struct{}
	if err := xml.Unmarshal(b, &v); err != nil {
		t.Fatalf("plist is not XML: %v\n%s", err, b)
	}
	s := string(b)
	for _, want := range []string{
		"<string>fi.mahe.keyhole</string>",
		"<string>/opt/a&amp;b/&lt;keyhole&gt;</string>",
		"<string>daemon</string>",
		"<key>RunAtLoad</key>", "<key>KeepAlive</key>",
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

func TestInstallSystemdReinstallRestartsOnlyWhenChanged(t *testing.T) {
	unit := filepath.Join(t.TempDir(), "keyhole.service")
	if err := os.WriteFile(unit, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	f := &fakeSys{outputs: map[string]string{showEnv: "WAYLAND_DISPLAY=wayland-0\n"}}
	if err := installSystemd(unit, []byte("new"), f.opts(nil)); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"systemctl --user daemon-reload",
		"systemctl --user enable --now keyhole.service",
		"systemctl --user restart keyhole.service",
		showEnv,
	}
	if strings.Join(f.calls, "|") != strings.Join(want, "|") {
		t.Fatalf("calls = %q, want %q", f.calls, want)
	}
	f.calls = nil
	if err := installSystemd(unit, []byte("new"), f.opts(nil)); err != nil {
		t.Fatal(err)
	}
	for _, c := range f.calls {
		if strings.Contains(c, "restart") {
			t.Errorf("unchanged reinstall restarted: %q", f.calls)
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

const plistLabel = "gui/501/fi.mahe.keyhole"
const lcPrint = "launchctl print " + plistLabel

func TestInstallLaunchd(t *testing.T) {
	plist := filepath.Join(t.TempDir(), "LaunchAgents", "fi.mahe.keyhole.plist")
	// Fresh: not loaded.
	f := &fakeSys{failing: map[string]bool{lcPrint: true}}
	if err := installLaunchd(501, plist, []byte("v1"), f.opts(nil)); err != nil {
		t.Fatal(err)
	}
	want := []string{lcPrint, "launchctl bootstrap gui/501 " + plist}
	if strings.Join(f.calls, "|") != strings.Join(want, "|") {
		t.Fatalf("fresh calls = %q", f.calls)
	}
	// Loaded, unchanged: kickstart.
	f = &fakeSys{}
	if err := installLaunchd(501, plist, []byte("v1"), f.opts(nil)); err != nil {
		t.Fatal(err)
	}
	want = []string{lcPrint, "launchctl kickstart -k " + plistLabel}
	if strings.Join(f.calls, "|") != strings.Join(want, "|") {
		t.Fatalf("unchanged calls = %q", f.calls)
	}
	// Loaded, changed: bootout then bootstrap.
	f = &fakeSys{}
	if err := installLaunchd(501, plist, []byte("v2"), f.opts(nil)); err != nil {
		t.Fatal(err)
	}
	want = []string{lcPrint, "launchctl bootout " + plistLabel, "launchctl bootstrap gui/501 " + plist}
	if strings.Join(f.calls, "|") != strings.Join(want, "|") {
		t.Fatalf("changed calls = %q", f.calls)
	}
}

func TestUninstallAndStatusLaunchd(t *testing.T) {
	plist := filepath.Join(t.TempDir(), "k.plist")
	_ = os.WriteFile(plist, []byte("p"), 0o644)
	f := &fakeSys{}
	if err := uninstallLaunchd(501, plist, f.opts(nil)); err != nil {
		t.Fatal(err)
	}
	want := []string{lcPrint, "launchctl bootout " + plistLabel}
	if strings.Join(f.calls, "|") != strings.Join(want, "|") {
		t.Fatalf("calls = %q", f.calls)
	}
	if _, err := os.Stat(plist); !errors.Is(err, os.ErrNotExist) {
		t.Error("plist still present")
	}
	// Not loaded, no plist: fine, no bootout.
	f = &fakeSys{failing: map[string]bool{lcPrint: true}}
	if err := uninstallLaunchd(501, plist, f.opts(nil)); err != nil {
		t.Fatal(err)
	}
	if len(f.calls) != 1 {
		t.Errorf("calls = %q", f.calls)
	}
	s, err := statusLaunchd(501, plist, f.opts(nil))
	if err != nil || !strings.Contains(s, "not loaded") || !strings.Contains(s, "not installed") {
		t.Errorf("status = %q, %v", s, err)
	}
}
