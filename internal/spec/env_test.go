package spec

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/keyhole-mcp/keyhole/internal/config"
	"github.com/keyhole-mcp/keyhole/internal/secrets"
)

func newResolver(f *secrets.Fake) *secrets.Resolver {
	return secrets.NewResolver([]secrets.Provider{f}, time.Minute, nil)
}

func hasEnv(env []string, kv string) bool { return slices.Contains(env, kv) }

func envIndex(env []string, key string) int {
	for i, e := range env {
		if strings.HasPrefix(e, key+"=") {
			return i
		}
	}
	return -1
}

func TestBuildEnvOrder(t *testing.T) {
	t.Setenv("PATH", "/bin")
	f := &secrets.Fake{SchemeName: "keyring", Sets: map[string]map[string]string{}}
	f2 := &secrets.Fake{SchemeName: "op-env", Sets: map[string]map[string]string{
		"A": {"X": "fromA", "Y": "fromA", "Z": "fromA"},
		"B": {"X": "fromB", "Y": "fromB"},
	}}
	r := secrets.NewResolver([]secrets.Provider{f, f2}, time.Minute, nil)
	s := Server{Command: "c", EnvFrom: []string{"op-env:A", "op-env:B"},
		Env: map[string]string{"Y": "fromEnv", "PATH": "/override"}}
	res, err := Resolve(context.Background(), s, "/proj", r, config.EnvConfig{})
	if err != nil {
		t.Fatal(err)
	}
	for _, kv := range []string{"X=fromB", "Y=fromEnv", "Z=fromA", "PATH=/override"} {
		if !hasEnv(res.Env, kv) {
			t.Errorf("missing %q in key set %v", kv, envKeys(res.Env))
		}
	}
	if hasEnv(res.Env, "PATH=/bin") {
		t.Error("base PATH should be overridden")
	}
	if envIndex(res.Env, "PATH") < 0 || envIndex(res.Env, "Z") < 0 {
		t.Fatal("keys missing")
	}
}

func TestBuildEnvValuesVerbatim(t *testing.T) {
	f2 := &secrets.Fake{SchemeName: "op-env", Sets: map[string]map[string]string{
		"A": {"V": "a\nb=c${x}$${y}"},
	}}
	res, err := Resolve(context.Background(), Server{Command: "c", EnvFrom: []string{"op-env:A"}}, "/p", newResolver(f2), config.EnvConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if !hasEnv(res.Env, "V=a\nb=c${x}$${y}") {
		t.Fatal("value altered")
	}
}

func TestEnvExpandsRefs(t *testing.T) {
	f := &secrets.Fake{SchemeName: "keyring", Values: map[string]string{"tok": "T0K"}}
	s := Server{URL: "http://h/?k=${keyring:tok}", Headers: map[string]string{"Authorization": "Bearer ${keyring:tok}"},
		Args: nil}
	res, err := Resolve(context.Background(), s, "/p", newResolver(f), config.EnvConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if res.URL.Reveal() != "http://h/?k=T0K" || res.Headers["Authorization"].Reveal() != "Bearer T0K" {
		t.Fatal("not expanded")
	}
	s2 := Server{Command: "c", Args: []string{"--k=${keyring:tok}"}}
	res, err = Resolve(context.Background(), s2, "/p", newResolver(f), config.EnvConfig{})
	if err != nil || res.Args[0] != "--k=T0K" {
		t.Fatalf("%v %v", res.Args, err)
	}
}

func TestDaemonEnvNotInherited(t *testing.T) {
	t.Setenv("SECRET_X", "1")
	r := newResolver(&secrets.Fake{})
	res, err := Resolve(context.Background(), Server{Command: "c"}, "/p", r, config.EnvConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if envIndex(res.Env, "SECRET_X") >= 0 {
		t.Fatal("leaked")
	}
	res, err = Resolve(context.Background(), Server{Command: "c"}, "/p", r, config.EnvConfig{Inherit: []string{"SECRET_X", "UNSET_ZZ_1"}})
	if err != nil {
		t.Fatal(err)
	}
	if !hasEnv(res.Env, "SECRET_X=1") {
		t.Fatal("not inherited")
	}
	if envIndex(res.Env, "UNSET_ZZ_1") >= 0 {
		t.Fatal("unset name should be omitted")
	}
}

func TestRelativeCwd(t *testing.T) {
	r := newResolver(&secrets.Fake{})
	cases := []struct{ cwd, want string }{
		{"", "/proj"},
		{"sub/dir", filepath.Join("/proj", "sub/dir")},
		{"/abs", "/abs"},
	}
	for _, c := range cases {
		res, err := Resolve(context.Background(), Server{Command: "c", Cwd: c.cwd}, "/proj", r, config.EnvConfig{})
		if err != nil || res.Cwd != c.want {
			t.Errorf("cwd %q: got %q, %v want %q", c.cwd, res.Cwd, err, c.want)
		}
	}
}

func TestResolveErrorNamesNoSecret(t *testing.T) {
	r := newResolver(&secrets.Fake{SchemeName: "keyring", Values: map[string]string{"tok": "KNOWNSECRET"}})
	_, err := Resolve(context.Background(), Server{Command: "c", Env: map[string]string{
		"A": "${keyring:tok}", "B": "x${keyring:nope}"}}, "/p", r, config.EnvConfig{})
	if err == nil {
		t.Fatal("want error")
	}
	msg := err.Error()
	if !strings.Contains(msg, "env B") || !strings.Contains(msg, "${keyring:nope}") {
		t.Errorf("error should name field and ref: %v", err)
	}
	if strings.Contains(msg, "KNOWNSECRET") {
		t.Errorf("error leaks secret: %v", err)
	}
}

func TestResolveRejectsBadEnvFromKeys(t *testing.T) {
	for _, key := range []string{"", "A=B", "A\x00B"} {
		f := &secrets.Fake{SchemeName: "op-env", Sets: map[string]map[string]string{"E": {key: "SECRETVAL"}}}
		_, err := Resolve(context.Background(), Server{Command: "c", EnvFrom: []string{"op-env:E"}}, "/p", newResolver(f), config.EnvConfig{})
		if err == nil || !strings.Contains(err.Error(), "op-env:E") || strings.Contains(err.Error(), "SECRETVAL") {
			t.Errorf("key %q: err = %v", key, err)
		}
	}
}

func envKeys(env []string) []string {
	var k []string
	for _, e := range env {
		k = append(k, strings.SplitN(e, "=", 2)[0])
	}
	return k
}

func secretResolved() Resolved {
	return Resolved{
		Command: "cmd", Args: []string{"--tok=PLAINARG"}, Env: []string{"K=PLAINENV"}, Cwd: "/w",
		URL:     secrets.NewValue("http://h/?t=PLAINURL"),
		Headers: map[string]secrets.Value{"Authorization": secrets.NewValue("PLAINHDR")},
	}
}

func TestResolvedNeverPrintsSecrets(t *testing.T) {
	r := secretResolved()
	outs := []string{
		fmt.Sprintf("%v", r), fmt.Sprintf("%+v", r), fmt.Sprintf("%#v", r), fmt.Sprintf("%s", r),
		fmt.Sprintf("%v", &r), fmt.Sprintf("%+v", &r), r.String(),
	}
	var tb, jb strings.Builder
	slog.New(slog.NewTextHandler(&tb, nil)).Info("x", "r", r)
	slog.New(slog.NewJSONHandler(&jb, nil)).Info("x", "r", r)
	outs = append(outs, tb.String(), jb.String())
	for _, o := range outs {
		for _, bad := range []string{"PLAINARG", "PLAINENV", "PLAINURL", "PLAINHDR"} {
			if strings.Contains(o, bad) {
				t.Errorf("output leaks %s: %s", bad, o)
			}
		}
		if !strings.Contains(o, "cmd") {
			t.Errorf("output lacks command: %s", o)
		}
	}
	if !strings.Contains(r.String(), "K") || !strings.Contains(r.String(), "Authorization") {
		t.Errorf("want env key and header name: %s", r.String())
	}
}

func TestSharedKey(t *testing.T) {
	a, b := secretResolved(), secretResolved()
	if a.SharedKey() != b.SharedKey() {
		t.Fatal("not deterministic")
	}
	b.Headers = map[string]secrets.Value{"Authorization": secrets.NewValue("other")}
	if a.SharedKey() == b.SharedKey() {
		t.Fatal("header value must matter")
	}
	c := secretResolved()
	c.Args = []string{"--tok=", "PLAINARG"}
	if a.SharedKey() == c.SharedKey() {
		t.Fatal("arg boundaries must matter")
	}
	if _, err := json.Marshal(a); err != nil {
		t.Fatal(err)
	}
}

func TestResolveErrorShape(t *testing.T) {
	r := newResolver(&secrets.Fake{SchemeName: "keyring", Values: map[string]string{"tok": "KNOWNSECRET"}})
	_, err := Resolve(context.Background(), Server{Command: "c", Env: map[string]string{
		"API_TOKEN": "${op://Private/keyhole-test/password}"}}, "/p", r, config.EnvConfig{})
	want := `env API_TOKEN: resolve ${op://Private/keyhole-test/password}: no provider for scheme "op"`
	if err == nil || err.Error() != want {
		t.Fatalf("error\n got %v\nwant %s", err, want)
	}
}
