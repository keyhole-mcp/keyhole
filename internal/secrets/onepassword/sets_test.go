package onepassword

import (
	"slices"
	"testing"

	"github.com/keyhole-mcp/keyhole/internal/secrets"
	"github.com/keyhole-mcp/keyhole/internal/spec"
)

// envFrom accepts exactly the schemes in spec.SetSchemes, so each provider
// must resolve sets exactly when its scheme is listed there.
func TestSetSupportMatchesSpec(t *testing.T) {
	for _, p := range []secrets.Provider{&opProvider{}, &envProvider{}} {
		_, isSet := p.(secrets.SetProvider)
		if listed := slices.Contains(spec.SetSchemes, p.Scheme()); isSet != listed {
			t.Errorf("%s: SetProvider = %v, in spec.SetSchemes = %v", p.Scheme(), isSet, listed)
		}
	}
}
