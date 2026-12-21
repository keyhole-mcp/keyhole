// Package claudecode emits keyhole endpoints into Claude Code's .mcp.json.
package claudecode

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/keyhole-mcp/keyhole/internal/harness"
)

func init() { harness.Register(emitter{}) }

type emitter struct{}

func (emitter) Name() string { return "claude-code" }

func (emitter) DefaultPath(projectDir string) string { return filepath.Join(projectDir, ".mcp.json") }

func (emitter) Write(path string, entries []harness.Entry, prev []string, force bool) ([]string, error) {
	root := map[string]any{}
	data, err := os.ReadFile(path)
	switch {
	case err == nil && len(bytes.TrimSpace(data)) > 0:
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.UseNumber()
		if err := dec.Decode(&root); err != nil {
			return nil, fmt.Errorf("parse %s: not a JSON object (%w); not overwriting", path, err)
		}
		if root == nil {
			return nil, fmt.Errorf("parse %s: not a JSON object (null); not overwriting", path)
		}
		if _, err := dec.Token(); err != io.EOF {
			return nil, fmt.Errorf("parse %s: unexpected content after the JSON object; not overwriting", path)
		}
	case err != nil && !errors.Is(err, os.ErrNotExist):
		return nil, err
	}
	servers := map[string]any{}
	if v, ok := root["mcpServers"]; ok {
		if servers, ok = v.(map[string]any); !ok {
			return nil, fmt.Errorf("parse %s: mcpServers is not an object; not overwriting", path)
		}
	}
	managed, err := harness.Merge(servers, path, entries, prev, force, func(e harness.Entry) any {
		h := map[string]any{}
		for k, v := range e.Headers {
			h[k] = v
		}
		return map[string]any{"type": "http", "url": e.URL, "headers": h}
	})
	if err != nil {
		return nil, err
	}
	if _, had := root["mcpServers"]; had || len(servers) > 0 {
		root["mcpServers"] = servers
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(root); err != nil {
		return nil, err
	}
	if err := harness.WriteFileAtomic(path, buf.Bytes()); err != nil {
		return nil, err
	}
	return managed, nil
}
