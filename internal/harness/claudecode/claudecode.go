// Package claudecode emits keyhole endpoints into Claude Code's .mcp.json.
package claudecode

import (
	"path/filepath"

	"github.com/keyhole-mcp/keyhole/internal/harness"
)

func init() { harness.Register(emitter{}) }

type emitter struct{}

func (emitter) Name() string { return "claude-code" }

func (emitter) DefaultPath(projectDir string) string { return filepath.Join(projectDir, ".mcp.json") }

// Detect implements harness.Emitter.
func (emitter) Detect(projectDir string) bool {
	return harness.IsDir(filepath.Join(projectDir, ".claude")) || harness.IsFile(filepath.Join(projectDir, ".mcp.json"))
}

func (emitter) Write(path string, entries []harness.Entry, prev []string, force bool) ([]string, error) {
	return harness.WriteMCPServersJSON(path, entries, prev, force, func(e harness.Entry) any {
		h := map[string]any{}
		for k, v := range e.Headers {
			h[k] = v
		}
		return map[string]any{"type": "http", "url": e.URL, "headers": h}
	})
}
