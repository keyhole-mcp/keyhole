package control

import "net"

// ListenForUID is Listen accepting only peers with uid.
func ListenForUID(sockPath string, uid int) (net.Listener, error) {
	return listenUID(sockPath, uid, nil)
}

// ListenForUIDReport is ListenReport accepting only peers with uid.
var ListenForUIDReport = listenUID
