// Package spec models keyhole.json: the unresolved server specs that clients
// submit and the daemon persists, validates and hashes for approvals.
package spec

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/keyhole-mcp/keyhole/internal/subst"
)

var nameRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// ReservedName is the name of keyhole's built-in server, which every profile
// gets; a keyhole.json must not use it.
const ReservedName = "keyhole"

// File is the top-level keyhole.json document.
type File struct {
	MCPServers map[string]Server `json:"mcpServers"`
}

// Server is one unresolved MCP server spec.
type Server struct {
	Type    string            `json:"type,omitempty"` // "", "stdio" or "http"
	Command string            `json:"command,omitempty"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	EnvFrom []string          `json:"envFrom,omitempty"`
	Cwd     string            `json:"cwd,omitempty"`
	URL     string            `json:"url,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	Shared  bool              `json:"shared"`
}

// Parse decodes keyhole.json, rejecting unknown fields.
func Parse(data []byte) (File, error) {
	var f File
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil {
		return File{}, fmt.Errorf("parse keyhole.json: %w", err)
	}
	if dec.More() {
		return File{}, fmt.Errorf("parse keyhole.json: trailing data")
	}
	return f, nil
}

// Kind returns the normalized type, "stdio" or "http", inferring it from the
// fields when Type is empty. It errors on ambiguous or mismatched specs.
func (s Server) Kind() (string, error) {
	switch s.Type {
	case "":
		switch {
		case s.Command != "" && s.URL != "":
			return "", fmt.Errorf("both command and url are set; set only one")
		case s.Command != "":
			return "stdio", nil
		case s.URL != "":
			return "http", nil
		}
		return "", fmt.Errorf("neither command nor url is set")
	case "stdio":
		if s.Command == "" {
			return "", fmt.Errorf("type stdio requires command")
		}
		if s.URL != "" {
			return "", fmt.Errorf("type stdio must not set url")
		}
		return "stdio", nil
	case "http":
		if s.URL == "" {
			return "", fmt.Errorf("type http requires url")
		}
		if s.Command != "" {
			return "", fmt.Errorf("type http must not set command")
		}
		return "http", nil
	}
	return "", fmt.Errorf("unknown type %q (want stdio or http)", s.Type)
}

// Validate checks every server in the file.
func (f File) Validate() error {
	names := make([]string, 0, len(f.MCPServers))
	for n := range f.MCPServers {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		if !nameRE.MatchString(n) {
			return fmt.Errorf("server name %q must match %s", n, nameRE)
		}
		if n == ReservedName {
			return fmt.Errorf("server name %q is reserved for keyhole's built-in server; rename it", n)
		}
		if err := f.MCPServers[n].validate(); err != nil {
			return fmt.Errorf("server %q: %w", n, err)
		}
	}
	return nil
}

func (s Server) validate() error {
	if _, err := s.Kind(); err != nil {
		return err
	}
	check := func(what, v string) error {
		if _, err := subst.Parse(v); err != nil {
			return fmt.Errorf("%s: %w", what, err)
		}
		return nil
	}
	for what, v := range map[string]string{"command": s.Command, "cwd": s.Cwd} {
		refs, err := subst.Parse(v)
		if err != nil {
			return fmt.Errorf("%s: %w", what, err)
		}
		if len(refs) > 0 {
			return fmt.Errorf("references are not allowed in %s", what)
		}
	}
	if err := check("url", s.URL); err != nil {
		return err
	}
	for i, a := range s.Args {
		if err := check(fmt.Sprintf("args[%d]", i), a); err != nil {
			return err
		}
	}
	for k, v := range s.Env {
		if !ValidEnvKey(k) {
			return fmt.Errorf("env key %q is invalid (must be non-empty without '=' or NUL)", k)
		}
		if err := check("env "+k, v); err != nil {
			return err
		}
	}
	for k, v := range s.Headers {
		if err := check("header "+k, v); err != nil {
			return err
		}
	}
	for _, e := range s.EnvFrom {
		if _, err := ParseEnvFrom(e); err != nil {
			return err
		}
	}
	return nil
}

// ValidEnvKey reports whether k can be used as an environment variable name.
func ValidEnvKey(k string) bool {
	return k != "" && !strings.ContainsAny(k, "=\x00")
}

// SetSchemes lists the reference schemes whose providers resolve a whole set
// of variables (secrets.SetProvider), the only ones envFrom accepts.
var SetSchemes = []string{"op-env"}

// ParseEnvFrom parses an envFrom entry "<scheme>:<ref>"; scheme must be one
// of SetSchemes.
func ParseEnvFrom(e string) (subst.Ref, error) {
	scheme, ref, ok := strings.Cut(e, ":")
	if !ok || ref == "" {
		return subst.Ref{}, fmt.Errorf("envFrom %q must be <scheme>:<ref>", e)
	}
	if !slices.Contains(subst.KnownSchemes, scheme) {
		return subst.Ref{}, fmt.Errorf("envFrom %q: unknown scheme %q", e, scheme)
	}
	if !slices.Contains(SetSchemes, scheme) {
		return subst.Ref{}, fmt.Errorf("envFrom %q: scheme %q has no variable sets; envFrom takes %s:<name>",
			e, scheme, strings.Join(SetSchemes, ":<name> or "))
	}
	return subst.Ref{Scheme: scheme, Path: ref}, nil
}

// NeedsApproval is the rule for the approval gate: every local process, and
// any server that references secrets. Remote servers without references have
// no process and no secrets. approval.Request.NeedsApproval applies it too.
func NeedsApproval(stdio bool, refs int) bool { return stdio || refs > 0 }

// NeedsApproval reports whether starting the server goes through the
// approval gate.
func (s Server) NeedsApproval() bool {
	k, _ := s.Kind()
	return NeedsApproval(k == "stdio", len(s.Refs()))
}

// Refs lists the unique references the server needs, including envFrom
// entries as pseudo-refs. Invalid strings are skipped; Validate reports them.
func (s Server) Refs() []subst.Ref {
	var out []subst.Ref
	add := func(r subst.Ref) {
		if !slices.Contains(out, r) {
			out = append(out, r)
		}
	}
	addStr := func(v string) {
		rs, _ := subst.Parse(v)
		for _, r := range rs {
			add(r)
		}
	}
	addStr(s.Command)
	for _, a := range s.Args {
		addStr(a)
	}
	for _, k := range sortedKeys(s.Env) {
		addStr(s.Env[k])
	}
	addStr(s.Cwd)
	addStr(s.URL)
	for _, k := range sortedKeys(s.Headers) {
		addStr(s.Headers[k])
	}
	for _, e := range s.EnvFrom {
		if r, err := ParseEnvFrom(e); err == nil {
			add(r)
		}
	}
	return out
}

// Hash returns the sha256 (hex) of the canonical JSON of the unresolved spec,
// with Type normalized. Map keys are sorted by encoding/json.
func (s Server) Hash() string {
	if k, err := s.Kind(); err == nil {
		s.Type = k
	}
	b, _ := json.Marshal(s)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
