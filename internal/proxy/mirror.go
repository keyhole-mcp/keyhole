package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"slices"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// mirror is the endpoint's copy of the backend's lists. Each entry holds the
// JSON of the upstream definition last registered on the server.
type mirror struct {
	mu        sync.Mutex // serializes syncs
	tools     map[string][]byte
	prompts   map[string][]byte
	resources map[string][]byte
	templates map[string][]byte

	smu     sync.Mutex // guards the fields below
	done    map[string]bool
	pending map[string]bool
	running bool
}

func (m *mirror) init() {
	m.tools, m.prompts, m.resources, m.templates = map[string][]byte{}, map[string][]byte{}, map[string][]byte{}, map[string][]byte{}
	m.done, m.pending = map[string]bool{}, map[string]bool{}
}

func (m *mirror) synced(kind string) bool {
	m.smu.Lock()
	defer m.smu.Unlock()
	return m.done[kind]
}

// sync lists kind ("tools", "prompts" or "resources", which includes
// templates) upstream and updates the server to match.
func (e *Endpoint) sync(ctx context.Context, kind string) error {
	m := &e.mirror
	m.mu.Lock()
	defer m.mu.Unlock()
	b, err := e.acquire(ctx)
	if err != nil {
		return err
	}
	defer e.m.Release(e.d.Key)
	cs := b.Session()
	var caps *mcp.ServerCapabilities
	if ir := cs.InitializeResult(); ir != nil {
		caps = ir.Capabilities
	}
	switch kind {
	case "tools":
		err = e.syncTools(ctx, cs, caps == nil || caps.Tools != nil)
	case "prompts":
		err = e.syncPrompts(ctx, cs, caps == nil || caps.Prompts != nil)
	case "resources":
		err = e.syncResources(ctx, cs, caps == nil || caps.Resources != nil)
	}
	if err != nil {
		return b.Err(err)
	}
	m.smu.Lock()
	m.done[kind] = true
	m.smu.Unlock()
	return nil
}

func collect[T any](seq func(func(T, error) bool)) ([]T, error) {
	var out []T
	for v, err := range seq {
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

func (e *Endpoint) syncTools(ctx context.Context, cs *mcp.ClientSession, has bool) error {
	var list []*mcp.Tool
	if has {
		var err error
		if list, err = collect(cs.Tools(ctx, nil)); err != nil {
			return err
		}
	}
	e.reconcile("tool", e.mirror.tools, len(list), func(i int) (string, any) { return list[i].Name, list[i] },
		func(i int) { e.srv.AddTool(list[i], e.callTool) }, e.srv.RemoveTools)
	return nil
}

func (e *Endpoint) syncPrompts(ctx context.Context, cs *mcp.ClientSession, has bool) error {
	var list []*mcp.Prompt
	if has {
		var err error
		if list, err = collect(cs.Prompts(ctx, nil)); err != nil {
			return err
		}
	}
	e.reconcile("prompt", e.mirror.prompts, len(list), func(i int) (string, any) { return list[i].Name, list[i] },
		func(i int) { e.srv.AddPrompt(list[i], e.getPrompt) }, e.srv.RemovePrompts)
	return nil
}

func (e *Endpoint) syncResources(ctx context.Context, cs *mcp.ClientSession, has bool) error {
	var rs []*mcp.Resource
	var ts []*mcp.ResourceTemplate
	if has {
		var err error
		if rs, err = collect(cs.Resources(ctx, nil)); err != nil {
			return err
		}
		if ts, err = collect(cs.ResourceTemplates(ctx, nil)); err != nil {
			return err
		}
	}
	e.reconcile("resource", e.mirror.resources, len(rs), func(i int) (string, any) { return rs[i].URI, rs[i] },
		func(i int) { e.srv.AddResource(rs[i], e.readResource) }, e.srv.RemoveResources)
	e.reconcile("resource template", e.mirror.templates, len(ts), func(i int) (string, any) { return ts[i].URITemplate, ts[i] },
		func(i int) { e.srv.AddResourceTemplate(ts[i], e.readResource) }, e.srv.RemoveResourceTemplates)
	return nil
}

// reconcile makes the server hold exactly the n upstream items: it adds new
// or changed ones (verbatim) and removes those that are gone. An item the
// SDK rejects is skipped with a warning.
func (e *Endpoint) reconcile(what string, cur map[string][]byte, n int, item func(int) (string, any), add func(int), remove func(...string)) {
	seen := make(map[string]bool, n)
	var drop []string
	for i := range n {
		key, v := item(i)
		seen[key] = true
		js, err := json.Marshal(v)
		if old, ok := cur[key]; ok && err == nil && bytes.Equal(old, js) {
			continue
		}
		if err == nil && safely(func() { add(i) }) {
			cur[key] = js
			continue
		}
		slog.Warn("skipping invalid upstream definition", "server", e.d.Key.Server, "kind", what, "name", key)
		if _, ok := cur[key]; ok {
			delete(cur, key)
			drop = append(drop, key)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(cur)) {
		if !seen[key] {
			delete(cur, key)
			drop = append(drop, key)
		}
	}
	if len(drop) > 0 {
		remove(drop...)
	}
}

func safely(f func()) (ok bool) {
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	f()
	return true
}

// onListChanged resyncs kind in the background. Bursts coalesce: at most
// one resync loop runs, and it picks up kinds marked while it worked.
func (e *Endpoint) onListChanged(kind string) {
	m := &e.mirror
	m.smu.Lock()
	defer m.smu.Unlock()
	m.pending[kind] = true
	if m.running {
		return
	}
	e.mu.Lock()
	closed := e.closed
	if !closed {
		e.wg.Add(1)
	}
	e.mu.Unlock()
	if closed {
		return
	}
	m.running = true
	go func() {
		defer e.wg.Done()
		for {
			m.smu.Lock()
			kinds := slices.Sorted(maps.Keys(m.pending))
			clear(m.pending)
			if len(kinds) == 0 {
				m.running = false
				m.smu.Unlock()
				return
			}
			m.smu.Unlock()
			for _, k := range kinds {
				if err := e.sync(e.ctx, k); err != nil && e.ctx.Err() == nil {
					slog.Warn("mirror resync failed", "server", e.d.Key.Server, "kind", k, "err", err.Error())
				}
			}
		}
	}()
}
