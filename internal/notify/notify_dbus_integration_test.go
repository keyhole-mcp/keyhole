//go:build linux && integration

package notify

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

// privateBus starts a dbus-daemon with no service directories, so nothing
// is auto-started on it, and returns its address.
func privateBus(t *testing.T) string {
	t.Helper()
	bin, err := exec.LookPath("dbus-daemon")
	if err != nil {
		// In CI a skip would pass silently and hide that these tests never
		// ran; locally, a machine without D-Bus may skip them.
		if os.Getenv("GITHUB_ACTIONS") == "true" {
			t.Fatal("dbus-daemon not installed on the CI runner")
		}
		t.Skip("dbus-daemon not installed")
	}
	dir := t.TempDir()
	conf := filepath.Join(dir, "bus.conf")
	err = os.WriteFile(conf, []byte(`<!DOCTYPE busconfig PUBLIC "-//freedesktop//DTD D-Bus Bus Configuration 1.0//EN"
 "http://www.freedesktop.org/standards/dbus/1.0/busconfig.dtd">
<busconfig>
  <type>session</type>
  <listen>unix:dir=`+dir+`</listen>
  <auth>EXTERNAL</auth>
  <policy context="default">
    <allow send_destination="*" eavesdrop="true"/>
    <allow eavesdrop="true"/>
    <allow own="*"/>
  </policy>
</busconfig>
`), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), bin, "--config-file="+conf, "--nofork", "--print-address")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatalf("read bus address: %v", err)
	}
	return strings.TrimSpace(line)
}

type received struct {
	app, icon, summary, body string
	urgency                  byte
}

type fakeServer struct{ got chan received }

// capsServer is fakeServer with GetCapabilities.
type capsServer struct {
	fakeServer
	caps []string
}

func (c capsServer) GetCapabilities() ([]string, *dbus.Error) { return c.caps, nil }

func (f fakeServer) Notify(app string, _ uint32, icon, summary, body string, _ []string, hints map[string]dbus.Variant, _ int32) (uint32, *dbus.Error) {
	var u byte
	if v, ok := hints["urgency"]; ok {
		u, _ = v.Value().(byte)
	}
	f.got <- received{app, icon, summary, body, u}
	return 1, nil
}

// serveFake serves a notification server without GetCapabilities.
func serveFake(t *testing.T, addr string) chan received {
	t.Helper()
	return serve(t, addr, nil)
}

// serveCaps serves one whose GetCapabilities returns caps.
func serveCaps(t *testing.T, addr string, caps ...string) chan received {
	t.Helper()
	return serve(t, addr, caps)
}

func serve(t *testing.T, addr string, caps []string) chan received {
	t.Helper()
	conn, err := dbus.Connect(addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	f := fakeServer{got: make(chan received, 4)}
	var obj any = f
	if caps != nil {
		obj = capsServer{f, caps}
	}
	if err := conn.Export(obj, "/org/freedesktop/Notifications", "org.freedesktop.Notifications"); err != nil {
		t.Fatal(err)
	}
	reply, err := conn.RequestName("org.freedesktop.Notifications", dbus.NameFlagDoNotQueue)
	if err != nil || reply != dbus.RequestNameReplyPrimaryOwner {
		t.Fatalf("request name: %v %v", reply, err)
	}
	return f.got
}

func notifyOn(t *testing.T, addr, summary, body string, critical bool) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return dbusNotifier{addr: func() string { return addr }}.Notify(ctx, summary, body, critical)
}

func TestNotifyCallsFreedesktop(t *testing.T) {
	addr := privateBus(t)
	got := serveCaps(t, addr, "body", "body-markup")
	if err := notifyOn(t, addr, "Blocked a web page", "x<y>", true); err != nil {
		t.Fatal(err)
	}
	r := <-got
	want := received{"keyhole", "dialog-warning", "Blocked a web page", "x&lt;y&gt;", 2}
	if r != want {
		t.Errorf("got %+v, want %+v", r, want)
	}
	if err := notifyOn(t, addr, "s", "b", false); err != nil {
		t.Fatal(err)
	}
	if r := <-got; r.urgency != 1 {
		t.Errorf("normal urgency = %d, want 1", r.urgency)
	}
}

func TestNotifyEscapesBody(t *testing.T) {
	addr := privateBus(t)
	got := serveCaps(t, addr, "body", "body-markup")
	if err := notifyOn(t, addr, "s", `<a href="x">&`, false); err != nil {
		t.Fatal(err)
	}
	if r := <-got; r.body != `&lt;a href="x"&gt;&amp;` {
		t.Errorf("body = %q", r.body)
	}
}

func TestNotifyNoServer(t *testing.T) {
	addr := privateBus(t)
	start := time.Now()
	if err := notifyOn(t, addr, "s", "b", false); err == nil {
		t.Fatal("Notify with no notification server returned nil")
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("Notify took %v", d)
	}
}

// A server without body-markup shows the body literally: escaping it would
// show "&amp;" instead of "&".
func TestNotifyPlainServerGetsRawBody(t *testing.T) {
	addr := privateBus(t)
	got := serveCaps(t, addr, "body")
	if err := notifyOn(t, addr, "s", "R&D <x>", false); err != nil {
		t.Fatal(err)
	}
	if r := <-got; r.body != "R&D <x>" {
		t.Errorf("body = %q, want it unescaped", r.body)
	}
}

// When the capabilities cannot be read, the body is escaped: an escape shown
// literally is harmless, markup rendered by mistake is not.
func TestNotifyEscapesWhenCapabilitiesUnknown(t *testing.T) {
	addr := privateBus(t)
	got := serveFake(t, addr)
	if err := notifyOn(t, addr, "s", "R&D", false); err != nil {
		t.Fatal(err)
	}
	if r := <-got; r.body != "R&amp;D" {
		t.Errorf("body = %q, want it escaped", r.body)
	}
}
