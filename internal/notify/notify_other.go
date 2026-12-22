//go:build !linux && !darwin

package notify

import (
	"context"
	"errors"

	"github.com/keyhole-mcp/keyhole/internal/events"
)

type unsupported struct{}

func newPlatform() events.Notifier { return unsupported{} }

func (unsupported) Notify(context.Context, string, string, bool) error { return errors.ErrUnsupported }
