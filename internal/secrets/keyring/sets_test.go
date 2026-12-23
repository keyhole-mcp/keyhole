package keyring

import (
	"slices"
	"testing"

	"github.com/keyhole-mcp/keyhole/internal/secrets"
	"github.com/keyhole-mcp/keyhole/internal/spec"
)

// envFrom accepts exactly the schemes in spec.SetSchemes, so this provider
// must resolve sets exactly when its scheme is listed there.
func TestSetSupportMatchesSpec(t *testing.T) {
	var p secrets.Provider = provider{}
	_, isSet := p.(secrets.SetProvider)
	if listed := slices.Contains(spec.SetSchemes, p.Scheme()); isSet != listed {
		t.Fatalf("%s: SetProvider = %v, in spec.SetSchemes = %v", p.Scheme(), isSet, listed)
	}
}
