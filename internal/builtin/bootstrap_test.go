package builtin

import (
	"regexp"
	"strings"
	"testing"

	"github.com/keyhole-mcp/keyhole/internal/spec"
)

func bootstrap(t *testing.T, st State) (string, BootstrapOutput) {
	t.Helper()
	res := call(t, st, "bootstrap", map[string]any{})
	if res.IsError {
		t.Fatalf("tool error: %s", text(res))
	}
	return text(res), structured[BootstrapOutput](t, res)
}

var jsonBlock = regexp.MustCompile("(?s)```json\n(.*?)```")

func TestBootstrapExamplesAreValid(t *testing.T) {
	txt, _ := bootstrap(t, newFake())
	blocks := jsonBlock.FindAllStringSubmatch(txt, -1)
	if len(blocks) < 4 {
		t.Fatalf("%d json examples, want at least 4", len(blocks))
	}
	var local, remote, envFrom, shared bool
	for i, b := range blocks {
		f, err := spec.Parse([]byte(b[1]))
		if err == nil {
			err = f.Validate()
		}
		if err != nil {
			t.Errorf("example %d: %v\n%s", i, err, b[1])
			continue
		}
		for _, s := range f.MCPServers {
			k, _ := s.Kind()
			local = local || k == "stdio"
			remote = remote || (k == "http" && len(s.Headers) > 0)
			envFrom = envFrom || len(s.EnvFrom) > 0
			shared = shared || s.Shared
		}
	}
	if !local || !remote || !envFrom || !shared {
		t.Errorf("examples cover local=%v remote-with-headers=%v envFrom=%v shared=%v; want all", local, remote, envFrom, shared)
	}
}

func TestBootstrapMarksEnabledSchemes(t *testing.T) {
	txt, out := bootstrap(t, newFake()) // schemes: keyring
	got := map[string]SchemeInfo{}
	for _, s := range out.Schemes {
		got[s.Scheme] = s
	}
	if !got["keyring"].Enabled || got["op"].Enabled || got["op-env"].Enabled {
		t.Fatalf("schemes = %+v", out.Schemes)
	}
	if got["op"].Table != "onepassword" || got["keyring"].Table != "keyring" {
		t.Fatalf("tables = %+v", out.Schemes)
	}
	if !regexp.MustCompile(`keyring.*enabled`).MatchString(txt) || !strings.Contains(txt, "[providers.onepassword]") {
		t.Errorf("text does not mark keyring enabled and name [providers.onepassword]:\n%s", txt)
	}
	if regexp.MustCompile("`op`[^\n]*: enabled").MatchString(txt) {
		t.Errorf("text marks op enabled:\n%s", txt)
	}
}

func TestBootstrapListsStoredServers(t *testing.T) {
	st := newFake()
	st.stored = &spec.File{MCPServers: map[string]spec.Server{"gh": {Command: "x"}, "db": {Command: "y"}}}
	txt, out := bootstrap(t, st)
	if strings.Join(out.Servers, ",") != "db,gh" {
		t.Fatalf("servers = %v", out.Servers)
	}
	if !strings.Contains(txt, "`db`") || !strings.Contains(txt, "`gh`") || !strings.Contains(txt, "add") {
		t.Errorf("text does not list the stored servers:\n%s", txt)
	}
	txt, out = bootstrap(t, newFake())
	if len(out.Servers) != 0 || !strings.Contains(txt, "No keyhole.json has been applied") {
		t.Errorf("no stored spec: servers=%v text:\n%s", out.Servers, txt)
	}
}

func TestBootstrapCoversRules(t *testing.T) {
	txt, _ := bootstrap(t, newFake())
	for _, want := range []string{"`env`", "`args`", "keyhole secret set", "`validate`", "keyhole apply", "never"} {
		if !strings.Contains(txt, want) {
			t.Errorf("text lacks %q", want)
		}
	}
}

// Clients that show only structuredContent, as Claude Code does, must still
// get the guide.
func TestBootstrapStructuredHasGuide(t *testing.T) {
	res := call(t, newFake(), "bootstrap", map[string]any{})
	out := structured[map[string]any](t, res)
	g, _ := out["guide"].(string)
	for _, w := range []string{"keyhole apply", `"mcpServers"`, "${keyring:"} {
		if !strings.Contains(g, w) {
			t.Errorf("structured guide lacks %q", w)
		}
	}
	if g != text(res) {
		t.Error("structured guide differs from the text content")
	}
}

// After the user applies, the workflow sends the agent to status.
func TestBootstrapWorkflowEndsWithStatus(t *testing.T) {
	txt, _ := bootstrap(t, newFake())
	start, end := strings.Index(txt, "## Workflow"), strings.Index(txt, "## Servers already applied")
	if start < 0 || end < start {
		t.Fatalf("no workflow section:\n%s", txt)
	}
	wf := txt[start:end]
	apply, status := strings.Index(wf, "keyhole apply"), strings.Index(wf, "`status`")
	if status < 0 || status < apply {
		t.Fatalf("workflow does not call status after keyhole apply:\n%s", wf)
	}
}
