//go:build manual

package onepassword

import (
	"context"
	"os"
	"testing"

	"github.com/keyhole-mcp/keyhole/internal/config"
)

// Run by hand with a real 1Password account:
//
//	KEYHOLE_TEST_OP_REF=op://Vault/Item/field KEYHOLE_TEST_OP_ENV=<environment> \
//	  go test -tags manual ./internal/secrets/onepassword -run Manual -v
func TestManualResolve(t *testing.T) {
	ref, env := os.Getenv("KEYHOLE_TEST_OP_REF"), os.Getenv("KEYHOLE_TEST_OP_ENV")
	if ref == "" && env == "" {
		t.Skip("set KEYHOLE_TEST_OP_REF and/or KEYHOLE_TEST_OP_ENV")
	}
	cfg := config.OnePasswordConfig{Enabled: true, Auth: "desktop", Account: os.Getenv("KEYHOLE_TEST_OP_ACCOUNT")}
	l := newLazy(cfg, newSDKClient)
	ctx := context.Background()
	if ref != "" {
		v, err := (&opProvider{do: l.do}).Resolve(ctx, ref)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("op ref resolved, %d bytes", len(v.Reveal()))
	}
	if env != "" {
		set, err := (&envProvider{do: l.do}).ResolveSet(ctx, env)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("environment resolved, %d variables", len(set))
	}
}
