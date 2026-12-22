//go:build integration

package e2e

import (
	"net/http"
	"strings"
	"testing"
)

func TestE2ESecurityEventAck(t *testing.T) {
	r := newRig(t)
	r.keyhole("apply")
	ep := readMCPJSON(t, r.project)["t"]
	req, err := http.NewRequestWithContext(t.Context(), "POST", ep.url, strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", "http://evil.example")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if out := r.keyhole("status"); !strings.Contains(out, "Blocked a web page") {
		t.Fatalf("status lacks the event:\n%s", out)
	}
	r.keyhole("status", "--ack")
	if out := r.keyhole("status"); strings.Contains(out, "security events") {
		t.Fatalf("event still listed after --ack:\n%s", out)
	}
	r.finish()
}
