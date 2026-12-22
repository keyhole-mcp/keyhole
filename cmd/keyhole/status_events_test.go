package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/keyhole-mcp/keyhole/internal/control"
)

// foreignOrigin sends n requests with a foreign Origin to the gh endpoint.
func (e *cliEnv) foreignOrigin(n int) {
	e.t.Helper()
	url, _ := e.mcpJSONServers()["gh"]["url"].(string)
	if url == "" {
		e.t.Fatal("no gh url in .mcp.json")
	}
	for range n {
		req, _ := http.NewRequestWithContext(e.t.Context(), "POST", url, strings.NewReader("{}"))
		req.Header.Set("Origin", "http://evil.example")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			e.t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != 403 {
			e.t.Fatalf("status %d", resp.StatusCode)
		}
	}
}

func TestStatusPrintsEventsFirst(t *testing.T) {
	e := newCLIEnv(t)
	e.startDaemon(true)
	e.writeSpec()
	if _, _, err := e.run("apply", "--project", e.project); err != nil {
		t.Fatal(err)
	}
	out, _, err := e.run("status")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "security events") {
		t.Fatalf("section shown without events:\n%s", out)
	}
	e.foreignOrigin(3)
	out, _, err = e.run("status")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out, "security events: 1\n") {
		t.Fatalf("status does not start with the events section:\n%s", out)
	}
	for _, want := range []string{"Blocked a web page (×3)", "A request with a foreign Host or Origin was refused.", "run keyhole status --ack to clear"} {
		if !strings.Contains(out, want) {
			t.Errorf("status lacks %q:\n%s", want, out)
		}
	}
}

func TestStatusAckClearsPrintedEvents(t *testing.T) {
	e := newCLIEnv(t)
	e.startDaemon(true)
	e.writeSpec()
	if _, _, err := e.run("apply", "--project", e.project); err != nil {
		t.Fatal(err)
	}
	e.foreignOrigin(1)
	out, _, err := e.run("status", "--ack")
	if err != nil || !strings.Contains(out, "Blocked a web page") {
		t.Fatalf("status --ack = %q, %v", out, err)
	}
	if strings.Contains(out, "run keyhole status --ack") {
		t.Errorf("--ack output still asks to run --ack:\n%s", out)
	}
	out, _, _ = e.run("status")
	if strings.Contains(out, "security events") {
		t.Fatalf("events still listed after --ack:\n%s", out)
	}
	e.foreignOrigin(1)
	var js control.StatusResponse
	out, _, err = e.run("status", "--json", "--ack")
	if err != nil || json.Unmarshal([]byte(out), &js) != nil || len(js.Events) != 1 {
		t.Fatalf("status --json --ack = %q, %v", out, err)
	}
	if out, _, _ := e.run("status"); strings.Contains(out, "security events") {
		t.Fatalf("--json --ack did not acknowledge:\n%s", out)
	}
}
