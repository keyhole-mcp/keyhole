package upstream

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/keyhole-mcp/keyhole/internal/secrets"
)

// errCrossOriginRedirect is returned when a backend redirects to another
// origin. The configured headers may carry secrets, so keyhole never follows.
var errCrossOriginRedirect = errors.New("redirect to another origin refused")

// newHTTPClient returns the client for an HTTP backend at rawURL. It injects
// headers only into requests to the configured origin and refuses redirects
// that leave that origin (scheme, host and port must match).
//
// onRefused, if not nil, is called each time a redirect is refused.
func newHTTPClient(rawURL string, headers map[string]secrets.Value, onRefused func()) (*http.Client, error) {
	rt, err := newHeaderTransport(http.DefaultTransport, rawURL, headers)
	if err != nil {
		return nil, err
	}
	return &http.Client{
		Transport: rt,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("stopped after 10 redirects")
			}
			if originOf(req.URL) != rt.origin {
				if onRefused != nil {
					onRefused()
				}
				return errCrossOriginRedirect
			}
			return nil
		},
	}, nil
}

// headerRT injects the configured headers into every request to origin.
// Configured values replace any header of the same name set by the caller.
type headerRT struct {
	base    http.RoundTripper
	origin  string
	headers map[string]secrets.Value
}

func newHeaderTransport(base http.RoundTripper, rawURL string, headers map[string]secrets.Value) (headerRT, error) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		// Never echo the URL: it may embed a secret.
		return headerRT{}, errors.New("invalid backend URL")
	}
	return headerRT{base: base, origin: originOf(u), headers: headers}, nil
}

func (h headerRT) RoundTrip(req *http.Request) (*http.Response, error) {
	if originOf(req.URL) != h.origin {
		return h.base.RoundTrip(req)
	}
	r := req.Clone(req.Context())
	for k, v := range h.headers {
		r.Header.Set(k, v.Reveal())
	}
	return h.base.RoundTrip(r)
}

// originOf returns scheme://host:port with the default port filled in and
// scheme and host lowercased.
func originOf(u *url.URL) string {
	scheme := strings.ToLower(u.Scheme)
	port := u.Port()
	if port == "" {
		switch scheme {
		case "http":
			port = "80"
		case "https":
			port = "443"
		}
	}
	return fmt.Sprintf("%s://%s:%s", scheme, strings.ToLower(u.Hostname()), port)
}
