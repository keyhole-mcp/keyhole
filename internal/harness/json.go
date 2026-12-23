package harness

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
)

// WriteMCPServersJSON merges entries (see Merge) into the "mcpServers" object
// of the JSON file at path, keeping its other content, and returns the sorted
// managed names. A file that is not a single JSON object, or whose mcpServers
// is not an object, is an error and stays untouched, even with force.
func WriteMCPServersJSON(path string, entries []Entry, previouslyManaged []string, force bool, build func(Entry) any) ([]string, error) {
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
	managed, err := Merge(servers, path, entries, previouslyManaged, force, build)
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
	if err := WriteFileAtomic(path, buf.Bytes()); err != nil {
		return nil, err
	}
	return managed, nil
}
