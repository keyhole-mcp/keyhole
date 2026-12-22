package events

import "path/filepath"

// Text returns the notification summary and body for an event. Both are
// short: the summary fits a notification title, the body one or two
// sentences. The project is shown by its base name; keyhole status shows
// the full path.
func Text(k Kind, s Source) (summary, body string) {
	project := filepath.Base(s.Project)
	switch k {
	case ControlOtherUser:
		if s.Detail == "0" {
			// The socket is 0600 in a 0700 directory: root is the only other
			// user that can reach it, most often through the user's own sudo.
			return "Blocked root", "root tried keyhole's control socket. Ran keyhole with sudo? Run it without."
		}
		return "Blocked another user", "uid " + s.Detail + " tried to use keyhole's control socket."
	case ControlPeerUnknown:
		return "Blocked unknown connection", "Could not identify a caller on keyhole's control socket."
	case AutoDenied:
		return s.Server + " still trying to start",
			"Denied " + s.Detail + " times in " + project + ". Likely your agent reconnecting; remove it from keyhole.json if unwanted."
	case RedirectRefused:
		return "Blocked redirect from " + s.Server, "It redirected to another site; headers not sent. If it moved, update its URL."
	case DataplaneForbidden:
		return "Blocked a web page", "A request with a foreign Host or Origin was refused."
	case DataplaneBadToken:
		return "Wrong token for " + s.Server, "In " + project + ". Removed and re-applied it? Restart your agent."
	}
	return "Security event", string(k)
}
