package keyring

import (
	"context"
	"errors"
	"testing"

	gokeyring "github.com/zalando/go-keyring"

	"github.com/keyhole-mcp/keyhole/internal/config"
	"github.com/keyhole-mcp/keyhole/internal/secrets"
)

func TestKeyringResolve(t *testing.T) {
	gokeyring.MockInit()
	if err := Set("acct", "s3cret"); err != nil {
		t.Fatal(err)
	}
	got, err := Lookup(context.Background(), "acct")
	if err != nil || got != "s3cret" {
		t.Fatalf("Lookup = %q, %v", got, err)
	}
	p := provider{}
	if p.Scheme() != "keyring" {
		t.Fatalf("scheme %q", p.Scheme())
	}
	v, err := p.Resolve(context.Background(), "acct")
	if err != nil || v.Reveal() != "s3cret" {
		t.Fatalf("Resolve err=%v", err)
	}
}

func TestKeyringNotFound(t *testing.T) {
	gokeyring.MockInit()
	_, err := provider{}.Resolve(context.Background(), "missing")
	if !errors.Is(err, secrets.ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
	if _, err := Lookup(context.Background(), "missing"); !errors.Is(err, secrets.ErrNotFound) {
		t.Fatalf("Lookup err = %v", err)
	}
}

func TestFactoryDisabled(t *testing.T) {
	cfg := config.Config{}
	p, err := factory(cfg)
	if p != nil || err != nil {
		t.Fatalf("disabled: %v %v", p, err)
	}
	cfg.Providers.Keyring.Enabled = true
	p, err = factory(cfg)
	if p == nil || err != nil {
		t.Fatalf("enabled: %v %v", p, err)
	}
}
