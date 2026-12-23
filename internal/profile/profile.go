// Package profile persists per-project profiles (unresolved specs, endpoint
// token, lifecycle metadata) so endpoint URLs and tokens survive restarts.
package profile

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/keyhole-mcp/keyhole/internal/spec"
)

// Profile is one project's server set and endpoint credential. Spec holds
// secret references only. Token is an endpoint credential and must never be
// logged.
type Profile struct {
	ID         string    `json:"id"`
	ProjectDir string    `json:"projectDir"`
	Token      string    `json:"token"`
	Spec       spec.File `json:"spec"`
	// Harnesses holds the harnesses applied to the project, each with the
	// names keyhole emitted into its file.
	Harnesses map[string][]string `json:"harnesses"`
	LastUsed  time.Time           `json:"lastUsed"`
	Updated   time.Time           `json:"updated"`
}

// UnmarshalJSON also reads profiles stored before a project could have
// several harnesses, which hold one harness name and its managed names.
func (p *Profile) UnmarshalJSON(data []byte) error {
	type plain Profile // without this method
	v := struct {
		*plain
		Harness string   `json:"harness"`
		Managed []string `json:"managed"`
	}{plain: (*plain)(p)}
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	if p.Harnesses == nil && v.Harness != "" && len(v.Managed) > 0 {
		p.Harnesses = map[string][]string{v.Harness: v.Managed}
	}
	return nil
}

// ID returns "<sanitized basename>-<8 hex of sha256(realpath)>" for projectDir.
func ID(projectDir string) (string, error) {
	abs, err := filepath.Abs(projectDir)
	if err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", fmt.Errorf("resolve project dir: %w", err)
	}
	var b strings.Builder
	for _, r := range strings.ToLower(filepath.Base(real)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	name := b.String()
	if len(name) > 32 {
		name = name[:32]
	}
	sum := sha256.Sum256([]byte(real))
	return name + "-" + hex.EncodeToString(sum[:])[:8], nil
}

// NewToken returns 32 random bytes, base64url without padding.
func NewToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// Diff compares server names of two specs; changed means same name with a
// different Server.Hash(). Results are sorted.
func Diff(old, new spec.File) (added, removed, changed []string) {
	for n, s := range new.MCPServers {
		o, ok := old.MCPServers[n]
		switch {
		case !ok:
			added = append(added, n)
		case o.Hash() != s.Hash():
			changed = append(changed, n)
		}
	}
	for n := range old.MCPServers {
		if _, ok := new.MCPServers[n]; !ok {
			removed = append(removed, n)
		}
	}
	sort.Strings(added)
	sort.Strings(removed)
	sort.Strings(changed)
	return
}

// Prunable reports whether the project dir is gone or the profile is unused
// for longer than maxAge. A zero LastUsed falls back to Updated; if both are
// zero only a missing dir makes the profile prunable. Only fs.ErrNotExist
// counts as gone: any other stat error (unmounted volume, permissions) keeps
// the profile and logs a warning.
func Prunable(p Profile, now time.Time, maxAge time.Duration) bool {
	if _, err := os.Stat(p.ProjectDir); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return true
		}
		slog.Warn("cannot check project dir; keeping profile", "profile", p.ID, "err", err)
		return false
	}
	last := p.LastUsed
	if last.IsZero() {
		last = p.Updated
	}
	if last.IsZero() {
		return false
	}
	return now.Sub(last) > maxAge
}

func (p Profile) clone() Profile {
	if p.Harnesses != nil {
		h := make(map[string][]string, len(p.Harnesses))
		for n, names := range p.Harnesses {
			h[n] = append([]string(nil), names...)
		}
		p.Harnesses = h
	}
	f := spec.File{}
	if p.Spec.MCPServers != nil {
		f.MCPServers = make(map[string]spec.Server, len(p.Spec.MCPServers))
		for n, s := range p.Spec.MCPServers {
			s.Args = append([]string(nil), s.Args...)
			s.EnvFrom = append([]string(nil), s.EnvFrom...)
			s.Env = copyMap(s.Env)
			s.Headers = copyMap(s.Headers)
			f.MCPServers[n] = s
		}
	}
	p.Spec = f
	return p
}

func copyMap(m map[string]string) map[string]string {
	if m == nil {
		return nil
	}
	o := make(map[string]string, len(m))
	for k, v := range m {
		o[k] = v
	}
	return o
}
