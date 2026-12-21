package spec

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/keyhole-mcp/keyhole/internal/config"
	"github.com/keyhole-mcp/keyhole/internal/secrets"
	"github.com/keyhole-mcp/keyhole/internal/subst"
)

var baseEnv = []string{"PATH", "HOME", "USER", "LANG", "TMPDIR"}

// Resolved is a spec with every reference expanded: a child-process launch
// description. Command, Args and Env carry plaintext. Fields are exported for
// exec and the HTTP proxy only; callers must never log or print them
// individually. Formatting, slog and JSON of a Resolved show only a summary
// (command, cwd, env keys, arg count, header names).
type Resolved struct {
	Command string
	Args    []string
	Env     []string // KEY=VAL
	Cwd     string
	URL     secrets.Value
	Headers map[string]secrets.Value
}

// Summary describes r without any secret values.
func (r Resolved) Summary() string {
	keys := make([]string, 0, len(r.Env))
	for _, e := range r.Env {
		k, _, _ := strings.Cut(e, "=")
		keys = append(keys, k)
	}
	return fmt.Sprintf("Resolved{command=%q cwd=%q env=%v args=%d headers=%v}",
		r.Command, r.Cwd, keys, len(r.Args), sortedKeys(r.Headers))
}

// String returns the redacted summary.
func (r Resolved) String() string { return r.Summary() }

// GoString returns the redacted summary (%#v).
func (r Resolved) GoString() string { return r.Summary() }

// Format prints the redacted summary under every verb.
func (r Resolved) Format(f fmt.State, _ rune) { _, _ = f.Write([]byte(r.Summary())) }

// LogValue prints the redacted summary in slog output.
func (r Resolved) LogValue() slog.Value { return slog.StringValue(r.Summary()) }

// MarshalJSON emits the redacted summary as a JSON string.
func (r Resolved) MarshalJSON() ([]byte, error) { return []byte(fmt.Sprintf("%q", r.Summary())), nil }

// SharedKey hashes everything that defines the backend process or connection,
// including revealed header values. It is computed in memory only and must
// never be persisted or logged.
func (r Resolved) SharedKey() string {
	h := sha256.New()
	put := func(s string) {
		var n [8]byte
		binary.BigEndian.PutUint64(n[:], uint64(len(s)))
		h.Write(n[:])
		h.Write([]byte(s))
	}
	put(r.Command)
	put(fmt.Sprint(len(r.Args)))
	for _, a := range r.Args {
		put(a)
	}
	put(fmt.Sprint(len(r.Env)))
	for _, e := range r.Env {
		put(e)
	}
	put(r.Cwd)
	put(r.URL.Reveal())
	put(fmt.Sprint(len(r.Headers)))
	for _, k := range sortedKeys(r.Headers) {
		put(k)
		put(r.Headers[k].Reveal())
	}
	return hex.EncodeToString(h.Sum(nil))
}

type envList struct {
	kv  []string
	idx map[string]int
}

func (l *envList) set(k, v string) {
	if i, ok := l.idx[k]; ok {
		l.kv[i] = k + "=" + v
		return
	}
	l.idx[k] = len(l.kv)
	l.kv = append(l.kv, k+"="+v)
}

// Resolve expands every reference in s and assembles the child environment:
// base names from the daemon env (PATH, HOME, USER, LANG, TMPDIR plus
// env.Inherit; unset names omitted), then each envFrom set in order, then
// env. Later entries win. Cwd defaults to projectDir; a relative cwd is
// joined to it. Values from envFrom sets are used verbatim.
func Resolve(ctx context.Context, s Server, projectDir string, r *secrets.Resolver, env config.EnvConfig) (Resolved, error) {
	expand := func(v string) (string, error) {
		return subst.Expand(v, func(ref subst.Ref) (string, error) {
			val, err := r.Resolve(ctx, ref)
			if err != nil {
				return "", err
			}
			return val.Reveal(), nil
		})
	}
	var out Resolved
	var err error
	if out.Command, err = expand(s.Command); err != nil {
		return Resolved{}, fmt.Errorf("command: %w", err)
	}
	for i, a := range s.Args {
		v, err := expand(a)
		if err != nil {
			return Resolved{}, fmt.Errorf("args[%d]: %w", i, err)
		}
		out.Args = append(out.Args, v)
	}

	l := &envList{idx: map[string]int{}}
	for _, n := range append(append([]string{}, baseEnv...), env.Inherit...) {
		if v, ok := os.LookupEnv(n); ok {
			l.set(n, v)
		}
	}
	for _, e := range s.EnvFrom {
		ref, err := ParseEnvFrom(e)
		if err != nil {
			return Resolved{}, err
		}
		set, err := r.ResolveSet(ctx, ref.Scheme, ref.Path)
		if err != nil {
			return Resolved{}, err
		}
		for _, k := range sortedKeys(set) {
			if !ValidEnvKey(k) {
				return Resolved{}, fmt.Errorf("envFrom %s: invalid env key %q", e, k)
			}
			l.set(k, set[k].Reveal())
		}
	}
	for _, k := range sortedKeys(s.Env) {
		v, err := expand(s.Env[k])
		if err != nil {
			return Resolved{}, fmt.Errorf("env %s: %w", k, err)
		}
		l.set(k, v)
	}
	out.Env = l.kv

	cwd, err := expand(s.Cwd)
	if err != nil {
		return Resolved{}, fmt.Errorf("cwd: %w", err)
	}
	switch {
	case cwd == "":
		cwd = projectDir
	case !filepath.IsAbs(cwd):
		cwd = filepath.Join(projectDir, cwd)
	}
	out.Cwd = cwd

	u, err := expand(s.URL)
	if err != nil {
		return Resolved{}, fmt.Errorf("url: %w", err)
	}
	out.URL = secrets.NewValue(u)
	if len(s.Headers) > 0 {
		out.Headers = make(map[string]secrets.Value, len(s.Headers))
		for k, v := range s.Headers {
			ev, err := expand(v)
			if err != nil {
				return Resolved{}, fmt.Errorf("header %s: %w", k, err)
			}
			out.Headers[k] = secrets.NewValue(ev)
		}
	}
	return out, nil
}
