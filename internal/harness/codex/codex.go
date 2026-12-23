// Package codex emits keyhole endpoints into Codex's .codex/config.toml.
// Existing content is round-tripped through a generic map, so comments and
// key order of the user's file are not preserved.
package codex

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/pelletier/go-toml/v2"

	"github.com/keyhole-mcp/keyhole/internal/harness"
)

func init() { harness.Register(emitter{}) }

type emitter struct{}

func (emitter) Name() string { return "codex" }

func (emitter) DefaultPath(projectDir string) string {
	return filepath.Join(projectDir, ".codex", "config.toml")
}

// Warnings implements harness.Warner.
func (emitter) Warnings() []string {
	return []string{"Codex only reads .codex/config.toml in trusted projects."}
}

// Detect implements harness.Emitter.
func (emitter) Detect(projectDir string) bool {
	return harness.IsDir(filepath.Join(projectDir, ".codex"))
}

func (emitter) Write(path string, entries []harness.Entry, prev []string, force bool) ([]string, error) {
	root := map[string]any{}
	data, err := os.ReadFile(path)
	switch {
	case err == nil:
		if err := toml.Unmarshal(data, &root); err != nil {
			return nil, fmt.Errorf("parse %s: %w; not overwriting", path, err)
		}
	case !errors.Is(err, os.ErrNotExist):
		return nil, err
	}
	servers := map[string]any{}
	if v, ok := root["mcp_servers"]; ok {
		if servers, ok = v.(map[string]any); !ok {
			return nil, fmt.Errorf("parse %s: mcp_servers is not a table; not overwriting", path)
		}
	}
	managed, err := harness.Merge(servers, path, entries, prev, force, func(e harness.Entry) any {
		h := map[string]any{}
		for k, v := range e.Headers {
			h[k] = v
		}
		return map[string]any{"url": e.URL, "http_headers": h, "startup_timeout_sec": int64(90)}
	})
	if err != nil {
		return nil, err
	}
	if _, had := root["mcp_servers"]; had || len(servers) > 0 {
		root["mcp_servers"] = servers
	}
	out, err := toml.Marshal(root)
	if err != nil {
		return nil, err
	}
	if err := harness.WriteFileAtomic(path, out); err != nil {
		return nil, err
	}
	return managed, nil
}
