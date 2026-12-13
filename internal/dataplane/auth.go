package dataplane

import (
	"crypto/subtle"
	"net"
	"strings"
	"time"
)

// hostAllowed reports whether the Host header names this listener. The
// hostname is compared case-insensitively; the port must match exactly.
func hostAllowed(host, listenAddr string) bool {
	h, p, err := net.SplitHostPort(host)
	if err != nil {
		return false
	}
	return allowedPort(h, p, listenAddr)
}

func allowedPort(h, p, listenAddr string) bool {
	lh, lp, err := net.SplitHostPort(listenAddr)
	if err != nil || p != lp {
		return false
	}
	h = strings.ToLower(h)
	return h == "localhost" || h == "127.0.0.1" || h == strings.ToLower(lh)
}

// originAllowed reports whether an Origin header is acceptable. An absent
// Origin (non-browser client) is fine; anything else must be plain-http
// localhost or 127.0.0.1 on the listen port.
func originAllowed(origin, listenAddr string) bool {
	if origin == "" {
		return true
	}
	rest, ok := strings.CutPrefix(strings.ToLower(origin), "http://")
	if !ok {
		return false
	}
	h, p, err := net.SplitHostPort(rest)
	if err != nil {
		return false
	}
	_, lp, err := net.SplitHostPort(listenAddr)
	if err != nil || p != lp {
		return false
	}
	return h == "localhost" || h == "127.0.0.1"
}

// bearerOK compares the Authorization header with the registered token in
// constant time. An empty registered token never matches.
func bearerOK(header, token string) bool {
	if token == "" {
		return false
	}
	scheme, got, ok := strings.Cut(header, " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") || got == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(token)) == 1
}

const statelessSince = "2026-07-28"

// useStateless reports whether the MCP-Protocol-Version header names a
// 2026-07-28 or later (YYYY-MM-DD) protocol. Missing or malformed values
// take the stateful path.
func useStateless(v string) bool {
	if _, err := time.Parse(time.DateOnly, v); err != nil {
		return false
	}
	return v >= statelessSince
}
