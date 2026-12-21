//go:build linux

package notify

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/godbus/dbus/v5"

	"github.com/keyhole-mcp/keyhole/internal/events"
)

// dbusNotifier calls org.freedesktop.Notifications.Notify on the session
// bus at addr(). It connects afresh for each notification, so a restarted
// bus or notification server is picked up.
type dbusNotifier struct{ addr func() string }

// newPlatform takes the bus address from the daemon's own environment,
// never from the systemd user manager: the approval dialog makes the same
// choice for the same reason (see internal/approval).
func newPlatform() events.Notifier {
	return dbusNotifier{addr: func() string { return os.Getenv("DBUS_SESSION_BUS_ADDRESS") }}
}

// Urgency levels of the freedesktop notification spec.
const (
	urgencyNormal   byte = 1
	urgencyCritical byte = 2
)

func (n dbusNotifier) Notify(ctx context.Context, summary, body string, critical bool) error {
	addr := n.addr()
	if addr == "" {
		return errors.New("notify: no session bus (DBUS_SESSION_BUS_ADDRESS is empty)")
	}
	conn, err := dbus.Connect(addr, dbus.WithContext(ctx))
	if err != nil {
		return fmt.Errorf("notify: connect to session bus: %w", err)
	}
	defer func() { _ = conn.Close() }()
	u := urgencyNormal
	if critical {
		u = urgencyCritical
	}
	call := conn.Object("org.freedesktop.Notifications", "/org/freedesktop/Notifications").CallWithContext(ctx,
		"org.freedesktop.Notifications.Notify", 0,
		"keyhole", uint32(0), "dialog-warning", summary, escapeMarkup(body), []string{},
		map[string]dbus.Variant{"urgency": dbus.MakeVariant(u)}, int32(-1))
	if call.Err != nil {
		return fmt.Errorf("notify: %w", call.Err)
	}
	return nil
}

// escapeMarkup escapes the body for servers with the body-markup
// capability, which render a subset of HTML; others show it literally,
// where the escapes are harmless.
func escapeMarkup(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}
