// Package cursor emits keyhole endpoints into Cursor's .cursor/mcp.json.
package cursor

import (
	"path/filepath"

	"github.com/keyhole-mcp/keyhole/internal/harness"
)

func init() { harness.Register(emitter{}) }

type emitter struct{}

func (emitter) Name() string { return "cursor" }

func (emitter) DefaultPath(projectDir string) string {
	return filepath.Join(projectDir, ".cursor", "mcp.json")
}

// Detect implements harness.Emitter.
func (emitter) Detect(projectDir string) bool {
	return harness.IsDir(filepath.Join(projectDir, ".cursor"))
}

func (emitter) Write(path string, entries []harness.Entry, prev []string, force bool) ([]string, error) {
	return harness.WriteMCPServersJSON(path, entries, prev, force, func(e harness.Entry) any {
		h := map[string]any{}
		for k, v := range e.Headers {
			h[k] = v
		}
		return map[string]any{"url": e.URL, "headers": h}
	})
}
