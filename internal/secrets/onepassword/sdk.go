package onepassword

import (
	"context"
	"fmt"

	sdk "github.com/1password/onepassword-sdk-go"

	"github.com/keyhole-mcp/keyhole/internal/config"
	"github.com/keyhole-mcp/keyhole/internal/version"
)

// sdkAPI wraps the real SDK client. It is exercised only by the manual test.
type sdkAPI struct{ c *sdk.Client }

func newSDKClient(ctx context.Context, cfg config.OnePasswordConfig, token string) (opAPI, error) {
	opts := []sdk.ClientOption{sdk.WithIntegrationInfo("keyhole", version.Version)}
	if cfg.Auth == "service-account" {
		opts = append(opts, sdk.WithServiceAccountToken(token))
	} else {
		opts = append(opts, sdk.WithDesktopAppIntegration(cfg.Account))
	}
	c, err := sdk.NewClient(ctx, opts...)
	if err != nil {
		return nil, err
	}
	return &sdkAPI{c: c}, nil
}

func (a *sdkAPI) Resolve(ctx context.Context, ref string) (string, error) {
	return a.c.Secrets().Resolve(ctx, ref)
}

func (a *sdkAPI) EnvGetSecret(ctx context.Context, env, name string) (string, error) {
	s, err := a.c.Environments().GetSecret(ctx, env, name, true)
	if err != nil {
		return "", err
	}
	return s.Value, nil
}

func (a *sdkAPI) EnvListSecrets(ctx context.Context, env string) (map[string]string, error) {
	list, err := a.c.Environments().ListSecrets(ctx, env, true)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(list))
	for _, s := range list {
		if _, dup := out[s.Name]; dup {
			return nil, fmt.Errorf("duplicate variable %q", s.Name)
		}
		out[s.Name] = s.Value
	}
	return out, nil
}
