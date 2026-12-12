package upstream

import (
	"net/http"

	"github.com/mahe-fi/keyhole/internal/secrets"
)

// headerRT injects the configured headers into every request. Configured
// values replace any header of the same name set by the caller.
type headerRT struct {
	base    http.RoundTripper
	headers map[string]secrets.Value
}

func (h headerRT) RoundTrip(req *http.Request) (*http.Response, error) {
	r := req.Clone(req.Context())
	for k, v := range h.headers {
		r.Header.Set(http.CanonicalHeaderKey(k), v.Reveal())
	}
	return h.base.RoundTrip(r)
}
