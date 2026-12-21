package upstream

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/keyhole-mcp/keyhole/internal/secrets"
)

type recordRT struct{ got *http.Request }

func (r *recordRT) RoundTrip(req *http.Request) (*http.Response, error) {
	r.got = req
	return &http.Response{StatusCode: 204, Body: http.NoBody, Request: req}, nil
}

func newHeaderRT(t *testing.T, rawURL string, base http.RoundTripper) headerRT {
	t.Helper()
	h, err := newHeaderTransport(base, rawURL, map[string]secrets.Value{"authorization": secrets.NewValue("Bearer configured")})
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestHeaderRTConfiguredHeaderOverridesCaller(t *testing.T) {
	rec := &recordRT{}
	h := newHeaderRT(t, "https://api.example/mcp", rec)
	req, _ := http.NewRequestWithContext(t.Context(), "POST", "https://api.example/mcp", http.NoBody)
	req.Header.Set("Authorization", "Bearer caller")
	resp, err := h.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if got := rec.got.Header.Values("Authorization"); len(got) != 1 || got[0] != "Bearer configured" {
		t.Fatalf("Authorization = %q", got)
	}
	if req.Header.Get("Authorization") != "Bearer caller" {
		t.Fatal("caller request was mutated")
	}
}

func TestHeaderRTInjectsOnlyForConfiguredOrigin(t *testing.T) {
	cases := map[string]bool{
		"https://api.example/mcp":         true,
		"https://API.example:443/other":   true,
		"http://api.example/mcp":          false, // scheme downgrade
		"https://api.example:8443/mcp":    false,
		"https://evil.example/mcp":        false,
		"https://api.example.evil.co/mcp": false,
	}
	for u, want := range cases {
		rec := &recordRT{}
		h := newHeaderRT(t, "https://api.example/mcp", rec)
		req, _ := http.NewRequestWithContext(t.Context(), "POST", u, http.NoBody)
		resp, err := h.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if got := rec.got.Header.Get("Authorization") != ""; got != want {
			t.Errorf("%s: injected=%v, want %v", u, got, want)
		}
	}
}

// The client keyhole hands to the SDK must refuse cross-origin redirects on its
// own, independent of the SDK's default redirect policy.
func TestHTTPClientRefusesCrossOriginRedirect(t *testing.T) {
	var sawAuth, hits, refused atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("Authorization") != "" {
			sawAuth.Add(1)
		}
	}))
	defer other.Close()
	same := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/same":
			same++
			http.Redirect(w, r, "/mcp", http.StatusTemporaryRedirect)
		case "/mcp":
			http.Redirect(w, r, other.URL+"/mcp", http.StatusTemporaryRedirect)
		}
	}))
	defer ts.Close()
	c, err := newHTTPClient(ts.URL+"/same", map[string]secrets.Value{"Authorization": secrets.NewValue("Bearer x")}, func() { refused.Add(1) })
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequestWithContext(t.Context(), "GET", ts.URL+"/same", http.NoBody)
	resp, err := c.Do(req)
	if err == nil {
		_ = resp.Body.Close()
		t.Fatal("expected cross-origin redirect to be refused")
	}
	if same != 1 {
		t.Fatalf("same-origin hop not followed (%d)", same)
	}
	if hits.Load() != 0 || sawAuth.Load() != 0 {
		t.Fatalf("redirect target contacted: %d hits, %d with Authorization", hits.Load(), sawAuth.Load())
	}
	if refused.Load() != 1 {
		t.Fatalf("refusal hook called %d times, want 1 (not for the same-origin hop)", refused.Load())
	}
}
