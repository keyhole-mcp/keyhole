# 0026. Desktop notifications for security events

Status: Accepted

## Context

Security-relevant events in the daemon reach the user only through channels they have to check themselves: the daemon log, `keyhole status`, `keyhole apply` output, or an MCP error that the harness may show only to the model. These events are: another user or an unidentifiable peer on the control socket, a server still started after its auto-deny, a backend redirect to another origin, a data-plane request with a foreign Host or Origin, and a wrong endpoint token. A sign that something is attacking keyhole should not depend on the user reading the journal. Some of these events usually have an innocent cause (an agent reconnecting to a denied server, a server that moved, a stale config after a re-apply), and an alarm that fires for those teaches the user to ignore it.

## Decision

- A new `internal/events` recorder receives every security event. It keeps an in-memory list in which repeats of the same kind, profile and server (for another user on the control socket, the same uid) merge into one counted entry. `keyhole status` shows the list first, and `keyhole status --ack` acknowledges up to the highest ID it printed. A merged repeat gets a new ID, so a repeat after `status` survives the acknowledgement. The list holds at most 100 entries, and the oldest are dropped with a count.
- Each event raises a desktop notification. It is shown at most once per kind, profile and server (per uid for another user on the control socket) in 10 minutes, and once per server per daemon run for a server still started after its auto-deny. Notifications are sent from one goroutine through a bounded queue, so reporting never blocks a request. Texts are short (a title of about 30 characters and one line of body), name the innocent cause where one exists, and name profile, server and project only.
- Linux: the daemon calls `org.freedesktop.Notifications.Notify` on the session bus from its own `DBUS_SESSION_BUS_ADDRESS` with `godbus/dbus`. This was an indirect dependency through go-keyring and is now a direct one. The body is escaped for servers that render markup. macOS: `/usr/bin/osascript` with `display notification`, with the text passed as argv.
- Events that have no log line today (refused redirect, data-plane 403 and 401) are logged by the recorder at most once per key per 10 minutes, so a flood of bad requests cannot flood the journal. Existing log lines are unchanged.
- `[notifications] desktop = false` turns the notifications off, leaving the list and log.
- Rejected:
  - `notify-send`: often not installed, and one more process.
  - `zenity --notification` or `kdialog --passivepopup`: unreliable on GNOME and inconsistent across desktops.
  - `UNUserNotificationCenter`: needs a signed app bundle.
  - Sending events to a user-configured command: a new way for the daemon to run code.
  - Keeping the list on disk: approvals and their state are memory-only (ADR 0006).

## Consequences

The user sees attacks and refusals without reading the log, and a machine without a desktop session still lists them in `keyhole status`. The list is lost when the daemon restarts. On macOS, notifications come from Script Editor, which the user may have to allow once. A notification failure (no bus, no notification server) is logged at debug level and does not affect the list. Later events, such as the OAuth ones in ADRs 0016, 0017 and 0019, report through the same recorder.
